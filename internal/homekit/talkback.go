package homekit

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/opus"
)

type speakerOutput interface {
	WriteOpus([]byte, uint32)
	Close()
}

// One speaker per accessory, one talker at a time. No network I/O on the
// shared SRTP reader. Never forward audio to a URL supplied by the viewer.
type speaker struct {
	muteIID uint64
	gate    atomic.Uint64 // odd while muted; invalidate queued audio on transitions
	busy    *sync.Mutex
	open    func() (speakerOutput, error)
}

func (s *server) enableSpeaker(stream *streams.Stream) bool {
	if stream == nil {
		return false
	}
	s.speaker = &speaker{
		muteIID: camera.AddSpeaker(s.accessory),
		busy:    new(sync.Mutex),
		open:    func() (speakerOutput, error) { return openBackchannel(stream) },
	}
	return true
}

func (s *speaker) setMuted(muted bool) { setGate(&s.gate, muted) }

func setGate(gate *atomic.Uint64, muted bool) {
	for {
		n := gate.Load()
		if (n&1 != 0) == muted || gate.CompareAndSwap(n, n+1) {
			return
		}
	}
}

type voicePacket struct {
	opus     []byte
	ticks    uint32
	received time.Time
	gate     uint64
	view     uint64
}

type talkSession struct {
	*speaker
	queue  chan voicePacket
	done   chan struct{}
	once   sync.Once
	paused atomic.Uint64
}

func (s *speaker) start() *talkSession {
	t := &talkSession{speaker: s, queue: make(chan voicePacket, 12), done: make(chan struct{})}
	go t.run()
	return t
}

func (t *talkSession) Close() { t.once.Do(func() { close(t.done) }) }

func (t *talkSession) Pause(paused bool) { setGate(&t.paused, paused) }

func (t *talkSession) WriteOpus(data []byte) {
	view := t.paused.Load()
	gate := t.gate.Load()
	if (gate|view)&1 != 0 {
		return
	}
	select {
	case <-t.done:
		return
	default:
	}
	// HomeKit uses a 16 kHz clock. Build the standard Opus clock from
	// packet duration, including multi-frame packets on cellular networks.
	ticks := opus.PacketSamples(data)
	if ticks == 0 {
		return
	}
	select {
	case t.queue <- voicePacket{ticks: ticks, opus: append([]byte(nil), data...), received: time.Now(), gate: gate, view: view}:
	default: // drop on overload rather than blocking other cameras
	}
}

func (t *talkSession) valid(pkt voicePacket) bool {
	select {
	case <-t.done:
		return false
	default:
		return t.gate.Load() == pkt.gate && t.paused.Load() == pkt.view && time.Since(pkt.received) < 300*time.Millisecond
	}
}

func (t *talkSession) run() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var out speakerOutput
	var last, retry time.Time
	var epoch, view uint64
	release := func() {
		if out != nil {
			out.Close()
			out = nil
			t.busy.Unlock()
		}
	}
	defer release()
	for {
		select {
		case <-t.done:
			return
		case <-ticker.C:
			if t.gate.Load() != epoch || t.paused.Load() != view || time.Since(last) > time.Second {
				release()
			}
		case pkt := <-t.queue:
			if !t.valid(pkt) || time.Now().Before(retry) {
				continue
			}
			if epoch != pkt.gate || view != pkt.view || time.Since(last) > time.Second {
				release()
			}
			if out == nil {
				if !t.busy.TryLock() {
					continue
				}
				dst, err := t.open()
				if err != nil {
					t.busy.Unlock()
					retry = time.Now().Add(3 * time.Second)
					log.Warn().Msg("[homekit] speaker unavailable")
					continue
				}
				out = dst
				epoch = pkt.gate
				view = pkt.view
			}
			last = time.Now()
			if t.valid(pkt) {
				out.WriteOpus(pkt.opus, pkt.ticks)
			}
		}
	}
}
