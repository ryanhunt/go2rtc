package tapo

import (
	"bytes"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/mpegts"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
)

type speakerConn struct {
	net.Conn
	response *strings.Reader
	writes   chan []byte
}

func (c *speakerConn) Read(b []byte) (int, error) { return c.response.Read(b) }
func (c *speakerConn) Write(b []byte) (int, error) {
	if _, body, ok := bytes.Cut(b, []byte("\r\n\r\n")); ok && bytes.HasPrefix(b, []byte("----client-stream-boundary--\r\nContent-Type: audio/mp2t")) {
		c.writes <- bytes.Clone(body)
	}
	return len(b), nil
}

func TestSpeakerChangeCodec(t *testing.T) {
	conn, peer := net.Pipe()
	defer peer.Close()
	wire := &speakerConn{
		Conn:     conn,
		response: strings.NewReader("----device-stream-boundary--\r\nContent-Type: application/json\r\n\r\n{\"params\":{\"session_id\":\"talk\"}}\r\n----device-stream-boundary----\r\n"),
		writes:   make(chan []byte, 4),
	}
	c := &Client{conn1: wire, Backchannel: true}
	defer c.Stop()
	speaker := c.GetMedias()[2]
	for _, codec := range []*core.Codec{
		{Name: core.CodecOpus, ClockRate: 48000, Channels: 2, PayloadType: 111},
		{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8},
	} {
		dst := transcode.MatchCodec(speaker, codec)
		if dst == nil || dst.Name != core.CodecPCMA {
			t.Fatalf("no speaker match for %v", codec)
		}
		track := core.NewReceiver(nil, codec)
		if err := c.AddTrack(speaker, dst, track); err != nil {
			t.Fatal(err)
		}
		if c.AddTrack(speaker, dst, core.NewReceiver(nil, codec)) == nil {
			t.Fatal("accepted a second microphone")
		}

		audio := []byte{0xf8, 0xff, 0xfe} // 20 ms Opus silence
		if codec.Name == core.CodecPCMA {
			audio = bytes.Repeat([]byte{0xab}, 160)
		}
		track.Input(&core.Packet{Payload: audio})
		demux := mpegts.NewDemuxer()
		for i := 0; i < 2; i++ {
			select {
			case b := <-wire.writes:
				p, err := demux.ReadPacket(bytes.NewReader(b))
				if err != nil {
					t.Fatal(err)
				}
				if i == 1 {
					if p == nil || p.PayloadType != mpegts.StreamTypePCMATapo || len(p.Payload) != 160 {
						t.Fatal("expected 20 ms of mono PCMA")
					}
					if codec.Name == core.CodecPCMA && !bytes.Equal(p.Payload, audio) {
						t.Fatal("PCMA changed during passthrough")
					}
				}
			case <-time.After(time.Second):
				t.Fatal("missing speaker output")
			}
		}
		track.Close()
	}
}
