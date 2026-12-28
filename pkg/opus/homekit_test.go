package opus

import "testing"

func TestPacketSamples(t *testing.T) {
	for _, tc := range []struct {
		payload []byte
		want    uint32
	}{
		{nil, 0}, {[]byte{0x48}, 0}, {[]byte{0x48, 1}, 960}, {[]byte{0x58, 1}, 2880},
		{[]byte{0x49, 1, 2}, 1920}, {[]byte{0x4b, 3, 1, 2, 3}, 2880},
		{[]byte{0x4b, 0}, 0}, {[]byte{0x4b, 7}, 0},
	} {
		if got := PacketSamples(tc.payload); got != tc.want {
			t.Errorf("payload %x: got %d, want %d", tc.payload, got, tc.want)
		}
	}
}
