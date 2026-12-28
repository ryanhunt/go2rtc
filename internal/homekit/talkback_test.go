package homekit

import (
	"bytes"
	"encoding/hex"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/homekit"
	"github.com/AlexxIT/go2rtc/pkg/pcm"
	"github.com/AlexxIT/go2rtc/pkg/srtp"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

// First packet of a synthetic 500 Hz mono test tone, 16 kHz libopus VoIP,
// 16 kbps, frame durations 20 and 60 ms. No camera or speech recordings.
const tone20 = "48822e5d6c7e40e60000074c06d0005ba61e0dadd48af9b7540457da8fe6136e7d097244e5f6d1ff058a4c8222c3a9dd9fb5d073ba5fa369c3d052110e3a9020"
const tone60 = "58e08b975b1f9267800001d357f6ef4c0b5306979728a62c9896d91e28b82da053e16a05e9a57a4af43f6860facee0e3667373cd2cb9d1fea8cded6571f5fcffe93a2ded3cc7391a8fbb0c16a52ff9e189666450fca13510c7bdbf368e9382bebadce38cc9c1d681c964b1f9f14cd3fa086ef1d947e724a804f9cbdc04b2d35e83dcce038f37a360ba906b467d69878cf3b32d617936d57b726e14576efebcbca0ffe193f15ae0"

func TestSpeakerOptInAndMute(t *testing.T) {
	s := &server{accessory: camera.NewAccessory("test", "test", "test", "1", "1")}
	view := &controllerView{server: s}
	mic := s.accessory.GetService("112").GetCharacter("11A").IID
	if s.enableSpeaker(nil) || s.accessory.GetService("113") != nil {
		t.Fatal("unexpected speaker")
	}
	if !s.enableSpeaker(streams.NewStream(nil)) {
		t.Fatal("missing speaker")
	}
	iid := s.speaker.muteIID
	if mic == iid || s.accessory.GetService("112").GetCharacter("11A").IID != mic {
		t.Fatal("changed microphone")
	}
	view.SetCharacteristic(nil, 1, mic, true)
	if view.GetCharacteristic(nil, 1, iid) != false {
		t.Fatal("microphone controls speaker")
	}
	view.SetCharacteristic(nil, 1, iid, true)
	if view.GetCharacteristic(nil, 1, iid) != true || s.GetAccessories(nil)[0].GetCharacterByID(iid).Value != true {
		t.Fatal("mute not reflected")
	}
	view.SetCharacteristic(nil, 1, iid, nil) // event subscription, no value
	if view.GetCharacteristic(nil, 1, iid) != true {
		t.Fatal("subscription changed mute")
	}
	view.SetCharacteristic(nil, 1, iid, float64(0))
	if view.GetCharacteristic(nil, 1, iid) != false {
		t.Fatal("failed to unmute")
	}
}

type localConn struct{ net.Conn }

func (localConn) LocalAddr() net.Addr    { return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)} }
func (c localConn) RemoteAddr() net.Addr { return c.LocalAddr() }

type testSpeaker struct {
	core.Connection
	packets chan *rtp.Packet
}

func (s *testSpeaker) Start() error { return nil }

func (s *testSpeaker) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	sender := core.NewSender(media, codec)
	sender.Handler = func(pkt *rtp.Packet) { s.packets <- pkt }
	if !transcode.SameFormat(codec, track.Codec) {
		sender.Handler = transcode.Handler(codec, track.Codec, sender.Handler)
		if sender.Handler == nil {
			return core.ErrCantGetTrack
		}
	}
	sender.HandleRTP(track)
	s.Senders = append(s.Senders, sender)
	return nil
}

// Send encrypted audio through the normal SRTP reader and stream negotiation.
func TestTalkbackLoopback(t *testing.T) {
	for _, ms := range []int{20, 60} {
		t.Run(strconv.Itoa(ms), func(t *testing.T) {
			codec := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8}
			decode := pcm.PCMAtoPCM
			if ms == 60 {
				codec = &core.Codec{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0}
				decode = pcm.PCMUtoPCM
			}
			dst := &testSpeaker{packets: make(chan *rtp.Packet, 2)}
			dst.Medias = []*core.Media{{Kind: core.KindAudio, Direction: core.DirectionSendonly, AllowTranscode: true, Codecs: []*core.Codec{codec}}}
			defer dst.Stop()
			stream := streams.NewStream(nil)
			stream.AddProducer(dst)
			s := &server{accessory: camera.NewAccessory("test", "test", "test", "1", "1")}
			if !s.enableSpeaker(stream) {
				t.Fatal("no speaker")
			}
			local := srtp.NewServer("127.0.0.1:0")
			remote := srtp.NewServer("127.0.0.1:0")
			c := homekit.NewConsumer(localConn{}, local)
			c.Talkback = s.speaker.start()
			defer c.Stop()
			keys := camera.SRTPCryptoSuite{MasterKey: strings.Repeat("x", 16), MasterSalt: strings.Repeat("y", 14)}
			c.SetOffer(&camera.SetupEndpointsRequest{SessionID: "trial", Address: camera.Address{IPAddr: "127.0.0.1"}, AudioCrypto: keys, VideoCrypto: keys})
			answer := c.GetAnswer()
			pt := byte(110)
			if ms == 60 {
				pt = 111
			}
			conf := camera.SelectedStreamConfiguration{
				Control:    camera.SessionControl{SessionID: "trial", Command: camera.SessionCommandStart},
				VideoCodec: camera.VideoCodecConfiguration{RTPParams: []camera.RTPParams{{SSRC: 21, PayloadType: 99}}},
				AudioCodec: camera.AudioCodecConfiguration{
					CodecType:   camera.AudioCodecTypeOpus,
					CodecParams: []camera.AudioCodecParameters{{Channels: 1, RTPTime: []byte{byte(ms)}}},
					RTPParams:   []camera.RTPParams{{SSRC: 22, PayloadType: pt}},
				},
			}
			if !c.SetConfig(&conf) {
				t.Fatal("setup")
			}
			peer := &srtp.Session{
				Local:        &srtp.Endpoint{Addr: "127.0.0.1", SSRC: 22, MasterKey: []byte(keys.MasterKey), MasterSalt: []byte(keys.MasterSalt)},
				Remote:       &srtp.Endpoint{Addr: "127.0.0.1", Port: uint16(local.Port()), SSRC: answer.AudioSSRC, MasterKey: []byte(answer.AudioCrypto.MasterKey), MasterSalt: []byte(answer.AudioCrypto.MasterSalt)},
				PayloadType:  pt,
				RTCPInterval: time.Minute,
			}
			remote.AddSession(peer)
			defer remote.DelSession(peer)
			data, _ := hex.DecodeString(map[int]string{20: tone20, 60: tone60}[ms])
			for i := 0; i < 2; i++ {
				pkt := &rtp.Packet{Header: rtp.Header{SequenceNumber: uint16(i + 1), Timestamp: uint32(i * ms * 16), Marker: i == 0}, Payload: data}
				if n, err := peer.WriteRTP(pkt); err != nil || n == 0 {
					t.Fatalf("send: %v", err)
				}
			}
			for i := 0; i < 2; i++ {
				var pkt *rtp.Packet
				select {
				case pkt = <-dst.packets:
				case <-time.After(2 * time.Second):
					t.Fatal("no speaker audio")
				}
				if pkt.PayloadType != codec.PayloadType || len(pkt.Payload) != ms*8 || pkt.Timestamp != uint32(i*ms*8) || pkt.SequenceNumber != uint16(i) {
					t.Fatalf("bad packet type=%d samples=%d timestamp=%d sequence=%d", pkt.PayloadType, len(pkt.Payload), pkt.Timestamp, pkt.SequenceNumber)
				}
				peak := 0
				for _, b := range pkt.Payload {
					peak = max(peak, int(decode(b)))
				}
				if peak < 500 {
					t.Fatalf("unexpected silence, peak=%d", peak)
				}
			}
			_ = c.Stop()
			if local.GetSession(21) != nil || local.GetSession(22) != nil {
				t.Fatal("SRTP sessions retained")
			}
			deadline := time.Now().Add(time.Second)
			for dst.Senders[0].HasParent() {
				if time.Now().After(deadline) {
					t.Fatal("speaker still attached")
				}
				time.Sleep(time.Millisecond)
			}
		})
	}
}

func TestNoAudioBackchannel(t *testing.T) {
	stream := streams.NewStream(nil)
	dst := &testSpeaker{}
	dst.Medias = []*core.Media{{Kind: core.KindAudio, Direction: core.DirectionRecvonly, Codecs: []*core.Codec{{Name: core.CodecPCMA, ClockRate: 8000}}}}
	stream.AddProducer(dst)
	if b, err := openBackchannel(stream); err == nil {
		b.Close()
		t.Fatal("attached speaker to a microphone-only stream")
	}
}

type fakeSpeaker struct {
	wrote  chan struct{}
	closed chan struct{}
}

func (f *fakeSpeaker) WriteOpus(_ []byte, _ uint32) { f.wrote <- struct{}{} }
func (f *fakeSpeaker) Close()                       { close(f.closed) }

func TestTalkbackDelayedOpen(t *testing.T) {
	tone, _ := hex.DecodeString(tone20)
	for _, action := range []string{"mute-unmute", "suspend-resume", "stop"} {
		t.Run(action, func(t *testing.T) {
			opened, ready := make(chan struct{}), make(chan struct{})
			fake := &fakeSpeaker{make(chan struct{}, 1), make(chan struct{})}
			s := &speaker{busy: new(sync.Mutex), open: func() (speakerOutput, error) { close(opened); <-ready; return fake, nil }}
			talk := s.start()
			defer talk.Close()
			talk.WriteOpus(tone)
			select {
			case <-opened:
			case <-time.After(2 * time.Second):
				t.Fatal("no connection")
			}
			if s.busy.TryLock() {
				t.Fatal("second speaker allowed")
			}
			switch action {
			case "mute-unmute":
				s.setMuted(true)
				talk.WriteOpus(tone)
				s.setMuted(false)
			case "suspend-resume":
				talk.Pause(true)
				talk.WriteOpus(tone)
				talk.Pause(false)
			case "stop":
				talk.Close()
				talk.WriteOpus(tone)
			}
			close(ready)
			select {
			case <-fake.closed:
			case <-time.After(2 * time.Second):
				t.Fatal("talk not released")
			}
			if len(fake.wrote) != 0 {
				t.Fatal("stale audio leaked")
			}
		})
	}
}

func TestTalkbackIdle(t *testing.T) {
	fake := &fakeSpeaker{make(chan struct{}, 1), make(chan struct{})}
	s := &speaker{busy: new(sync.Mutex), open: func() (speakerOutput, error) { return fake, nil }}
	talk := s.start()
	defer talk.Close()
	tone, _ := hex.DecodeString(tone20)
	talk.WriteOpus(tone)
	select {
	case <-fake.wrote:
	case <-time.After(time.Second):
		t.Fatal("no audio")
	}
	select {
	case <-fake.closed:
	case <-time.After(2 * time.Second):
		t.Fatal("idle connection not closed")
	}
}

// A speaker that accepts Opus must get the original encoded bytes.
func TestDirectOpus(t *testing.T) {
	for _, channels := range []uint8{0, 2} {
		dst := &testSpeaker{packets: make(chan *rtp.Packet, 2)}
		dst.Medias = []*core.Media{{Kind: core.KindAudio, Direction: core.DirectionSendonly, Codecs: []*core.Codec{{Name: core.CodecOpus, ClockRate: 48000, Channels: channels, PayloadType: 111}}}}
		defer dst.Stop()
		stream := streams.NewStream(nil)
		stream.AddProducer(dst)
		s := &server{accessory: camera.NewAccessory("test", "test", "test", "1", "1")}
		s.enableSpeaker(stream)
		talk := s.speaker.start()
		defer talk.Close()
		tone, _ := hex.DecodeString(tone60)
		talk.WriteOpus(tone)
		talk.WriteOpus(tone)
		for i := 0; i < 2; i++ {
			select {
			case packet := <-dst.packets:
				if !bytes.Equal(packet.Payload, tone) || packet.Timestamp != uint32(i*2880) || packet.PayloadType != 111 {
					t.Fatalf("incorrect Opus packet for %d channels", channels)
				}
			case <-time.After(time.Second):
				t.Fatal("no Opus audio")
			}
		}
		talk.Close()
	}
}

func TestControllerDisconnect(t *testing.T) {
	view := &controllerView{active: homekit.NewConsumer(localConn{}, srtp.NewServer("127.0.0.1:0"))}
	talk := new(speaker).start()
	view.active.Talkback = talk
	view.close()
	if view.active != nil {
		t.Fatal("active stream retained")
	}
	select {
	case <-talk.done:
	default:
		t.Fatal("speaker still active")
	}
}

func TestSpeakerHandoff(t *testing.T) {
	lock := new(sync.Mutex)
	first := &fakeSpeaker{make(chan struct{}, 2), make(chan struct{})}
	second := &fakeSpeaker{make(chan struct{}, 2), make(chan struct{})}
	start := func(out speakerOutput) *talkSession {
		s := &speaker{busy: lock, open: func() (speakerOutput, error) { return out, nil }}
		return s.start()
	}
	a, b := start(first), start(second)
	defer a.Close()
	defer b.Close()
	tone, _ := hex.DecodeString(tone20)
	a.WriteOpus(tone)
	select {
	case <-first.wrote:
	case <-time.After(time.Second):
		t.Fatal("first controller didn't acquire speaker")
	}
	b.WriteOpus(tone)
	select {
	case <-second.wrote:
		t.Fatal("second controller interrupted")
	case <-time.After(50 * time.Millisecond):
	}
	a.Close()
	select {
	case <-first.closed:
	case <-time.After(time.Second):
		t.Fatal("first controller didn't release")
	}
	deadline := time.After(time.Second)
	for {
		b.WriteOpus(tone)
		select {
		case <-second.wrote:
			return
		case <-time.After(10 * time.Millisecond):
		case <-deadline:
			t.Fatal("no handoff")
		}
	}
}

func TestSessionRegistrationFailure(t *testing.T) {
	for _, busy := range []bool{true, false} {
		addr := "127.0.0.1:0"
		if busy {
			conn, err := net.ListenPacket("udp", addr)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			addr = conn.LocalAddr().String()
		}
		local := srtp.NewServer(addr)
		c := homekit.NewConsumer(localConn{}, local)
		defer c.Stop()
		keys := camera.SRTPCryptoSuite{MasterKey: strings.Repeat("x", 16), MasterSalt: strings.Repeat("y", 14)}
		offer := &camera.SetupEndpointsRequest{SessionID: "failed", Address: camera.Address{IPAddr: "127.0.0.1"}, VideoCrypto: keys, AudioCrypto: keys}
		if !busy {
			offer.AudioCrypto.MasterKey = ""
		}
		c.SetOffer(offer)
		c.GetAnswer()
		conf := camera.SelectedStreamConfiguration{
			Control:    camera.SessionControl{SessionID: "failed", Command: camera.SessionCommandStart},
			VideoCodec: camera.VideoCodecConfiguration{RTPParams: []camera.RTPParams{{SSRC: 21, PayloadType: 99}}},
			AudioCodec: camera.AudioCodecConfiguration{CodecType: camera.AudioCodecTypeOpus, CodecParams: []camera.AudioCodecParameters{{Channels: 1, RTPTime: []byte{20}}}, RTPParams: []camera.RTPParams{{SSRC: 22, PayloadType: 110}}},
		}
		if c.SetConfig(&conf) || local.GetSession(21) != nil || local.GetSession(22) != nil {
			t.Fatalf("partial registration, busy=%v", busy)
		}
	}
}
