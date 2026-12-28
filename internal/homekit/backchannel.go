package homekit

import (
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/opus"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

// Only the controller's microphone attaches here. Live view has its own consumer.
type backchannel struct {
	core.Connection
	stream *streams.Stream
	write  core.HandlerFunc
	header rtp.Header
}

func openBackchannel(stream *streams.Stream) (*backchannel, error) {
	b := &backchannel{stream: stream}
	b.ID = core.NewID()
	b.FormatName = "homekit"
	b.Medias = []*core.Media{{
		Kind: core.KindAudio, Direction: core.DirectionRecvonly,
		Codecs: []*core.Codec{
			{Name: core.CodecOpus, ClockRate: 48000, Channels: 2, PayloadType: 111},
			{Name: core.CodecOpus, ClockRate: 48000, PayloadType: 111},
			{Name: core.CodecPCMA, ClockRate: 8000, PayloadType: 8},
			{Name: core.CodecPCMU, ClockRate: 8000, PayloadType: 0},
		},
	}}
	if err := stream.AddConsumer(b); err != nil {
		_ = b.Stop()
		return nil, err
	}
	return b, nil
}

func (b *backchannel) Start() error { return nil }

func (b *backchannel) AddTrack(*core.Media, *core.Codec, *core.Receiver) error {
	return core.ErrCantGetTrack
}

func (b *backchannel) GetTrack(media *core.Media, codec *core.Codec) (*core.Receiver, error) {
	track, err := b.Connection.GetTrack(media, codec)
	if err != nil {
		return nil, err
	}
	b.write = track.Input
	if codec.Name != core.CodecOpus {
		pcm := &core.Codec{Name: core.CodecPCML, ClockRate: 8000, PayloadType: core.PayloadTypeRAW}
		encode := transcode.Handler(codec, pcm, track.Input)
		if encode == nil {
			return nil, core.ErrCantGetTrack
		}
		b.write, err = opus.DecodeMono(int(pcm.ClockRate), encode)
		if err != nil {
			return nil, err
		}
	}
	b.header = rtp.Header{Version: 2, PayloadType: codec.PayloadType, SSRC: b.ID}
	return track, nil
}

func (b *backchannel) WriteOpus(payload []byte, ticks uint32) {
	b.write(&rtp.Packet{Header: b.header, Payload: payload})
	b.header.SequenceNumber++
	b.header.Timestamp += ticks
}

func (b *backchannel) Close() { b.stream.RemoveConsumer(b) }
