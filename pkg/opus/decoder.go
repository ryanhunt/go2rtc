package opus

import (
	"encoding/binary"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/pion/opus"
)

// DecodeMono decodes an Opus payload into little-endian mono PCM for
// a synchronous downstream converter. The output buffer is reused.
func DecodeMono(rate int, next core.HandlerFunc) (core.HandlerFunc, error) {
	decoder, err := opus.NewDecoderWithOutput(rate, 1)
	if err != nil {
		return nil, err
	}
	samples := make([]int16, rate*120/1000)
	buf := make([]byte, len(samples)*2)
	return func(pkt *core.Packet) {
		n, err := decoder.DecodeToInt16(pkt.Payload, samples)
		if err != nil || n == 0 {
			return
		}
		for i, v := range samples[:n] {
			binary.LittleEndian.PutUint16(buf[2*i:], uint16(v))
		}
		out := *pkt
		out.Payload = buf[:2*n]
		next(&out)
	}, nil
}
