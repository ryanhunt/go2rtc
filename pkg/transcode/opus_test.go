package transcode

import (
	"bytes"
	"testing"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/rtp"
)

func TestOpusDecode(t *testing.T) {
	// 20 ms of Opus silence, and six such frames in one 120 ms CBR packet.
	short := []byte{0xf8, 0xff, 0xfe}
	long := append([]byte{0xfb, 6}, bytes.Repeat(short[1:], 6)...)
	out := &core.Codec{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8}
	for _, channels := range []uint8{0, 1, 2} {
		in := &core.Codec{Name: core.CodecOpus, ClockRate: 48000, Channels: channels, PayloadType: 111}
		if CanTranscode(in, out) || !CanTranscode(out, in) {
			t.Fatal("Opus is decode-only")
		}
		var packets []*rtp.Packet
		convert := Handler(out, in, func(p *rtp.Packet) { packets = append(packets, p) })
		if convert == nil {
			t.Fatal("no Opus decoder")
		}
		for _, b := range [][]byte{short, {0xfb}, long, short} {
			convert(&rtp.Packet{Payload: b})
		}
		if len(packets) != 3 {
			t.Fatalf("channels %d: got %d packets, want 3", channels, len(packets))
		}
		var ts uint32
		for i, size := range []int{160, 960, 160} {
			p := packets[i]
			if p.Timestamp != ts || p.SequenceNumber != uint16(i) || p.PayloadType != 8 || len(p.Payload) != size {
				t.Fatalf("channels %d, packet %d: header=%+v, size=%d", channels, i, p.Header, len(p.Payload))
			}
			ts += uint32(size)
		}
	}
}
