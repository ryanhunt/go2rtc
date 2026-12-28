package tapo

import (
	"errors"
	"github.com/AlexxIT/go2rtc/pkg/core"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

// Shorten a requested setup timeout without having to wait for a real camera.
type setupConn struct {
	net.Conn
	deadline time.Time
}

func (c *setupConn) SetDeadline(t time.Time) error {
	c.deadline = t
	if !t.IsZero() {
		t = time.Now().Add(50 * time.Millisecond)
	}
	return c.Conn.SetDeadline(t)
}

func TestSetupTimeout(t *testing.T) {
	conn, peer := net.Pipe()
	defer conn.Close()
	defer peer.Close()
	go io.Copy(io.Discard, peer)
	wire := &setupConn{Conn: conn}
	// Bound a regression even if Request stops setting its own deadline.
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	start := time.Now()
	_, err := new(Client).Request(wire, []byte("{}"))
	if !errors.Is(err, os.ErrDeadlineExceeded) || time.Since(start) > time.Second {
		t.Fatalf("unbounded camera request: %v", err)
	}
	if !wire.deadline.IsZero() {
		t.Fatal("setup deadline carried over to streaming")
	}
}

func TestFailedSpeakerHeaderKeepsPreview(t *testing.T) {
	preview, view := net.Pipe()
	defer view.Close()
	wire, remote := net.Pipe()
	_ = remote.Close()
	c := &Client{conn1: preview, session1: "preview", conn2: wire, session2: "failed", Backchannel: true}
	defer c.Stop()
	media := c.GetMedias()[2]
	codec := media.Codecs[0]
	attach := func() (*core.Receiver, error) {
		track := core.NewReceiver(nil, codec)
		return track, c.AddTrack(media, codec, track)
	}
	if _, err := attach(); err == nil || c.conn2 != nil || c.sender != nil || c.session2 != "" {
		t.Fatal("stale session after header failure")
	}
	if err := preview.SetDeadline(time.Time{}); err != nil {
		t.Fatal("preview closed")
	}
	// Simulate a successful second handshake on a new secondary connection.
	next, other := net.Pipe()
	defer other.Close()
	go io.Copy(io.Discard, other)
	c.conn2, c.session2 = next, "retry"
	track, err := attach()
	if err != nil {
		t.Fatal(err)
	}
	track.Close()
	c.StopUnusedTracks()
	if c.conn2 != nil || c.sender != nil || preview.SetDeadline(time.Time{}) != nil {
		t.Fatal("idle speaker retained or preview closed")
	}
}
