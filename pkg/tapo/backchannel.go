package tapo

import (
	"bytes"
	"errors"
	"strconv"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/core"
	"github.com/AlexxIT/go2rtc/pkg/mpegts"
	"github.com/AlexxIT/go2rtc/pkg/transcode"
	"github.com/pion/rtp"
)

func (c *Client) AddTrack(media *core.Media, codec *core.Codec, track *core.Receiver) error {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	if c.sender != nil && c.sender.HasParent() {
		return errors.New("tapo: speaker already in use")
	}

	muxer := mpegts.NewMuxer()
	pid := muxer.AddTrack(mpegts.StreamTypePCMATapo, codec.ClockRate)
	sender := core.NewSender(media, codec)
	sender.Handler = func(packet *rtp.Packet) {
		// Discard queued speech after the microphone disconnects.
		if sender.HasParent() {
			b := muxer.GetPayload(pid, packet.Timestamp, packet.Payload)
			if err := c.WriteBackchannel(b); err != nil {
				// Stop using a failed transport. A subsequent attachment opens a new session.
				_ = c.conn2.Close()
			}
		}
	}
	if !transcode.SameFormat(codec, track.Codec) {
		sender.Handler = transcode.Handler(codec, track.Codec, sender.Handler)
		if sender.Handler == nil {
			return errors.New("tapo: unsupported audio conversion")
		}
	}

	if c.sender != nil {
		// Do not transfer queued speech to a new microphone.
		c.retireSpeaker()
	}
	if c.conn2 == nil {
		if err := c.SetupBackchannel(); err != nil {
			c.retireSpeaker()
			return err
		}
	}
	if err := c.WriteBackchannel(muxer.GetHeader()); err != nil {
		c.retireSpeaker()
		return err
	}
	c.sender = sender
	sender.HandleRTP(track)
	return nil
}

// StopUnusedTracks lets preview continue without reserving a separate
// speaker connection. A speaker-only connection is owned by Start/Stop.
func (c *Client) StopUnusedTracks() {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.sender != nil && !c.sender.HasParent() {
		c.retireSpeaker()
	}
}

// Caller holds stateMu. Only a secondary connection can be discarded
// independently of the running producer.
func (c *Client) retireSpeaker() {
	if c.conn2 != nil && c.conn2 != c.conn1 {
		_ = c.conn2.Close()
	}
	if c.sender != nil {
		c.sender.Close()
		c.sender.Wait()
		c.sender = nil
	}
	if c.conn2 != c.conn1 {
		c.conn2 = nil
		c.session2 = ""
	}
}

func (c *Client) SetupBackchannel() (err error) {
	// if conn1 is not used - we will use it for backchannel
	// or we need to start another conn for session2
	if c.session1 != "" {
		if c.conn2, err = c.newConn(); err != nil {
			return
		}
	} else {
		c.conn2 = c.conn1
	}

	c.session2, err = c.Request(c.conn2, []byte(`{"params":{"talk":{"mode":"aec"},"method":"get"},"seq":3,"type":"request"}`))
	return
}

func (c *Client) WriteBackchannel(body []byte) (err error) {
	// TODO: fixme (size)
	buf := bytes.NewBuffer(nil)
	buf.WriteString("----client-stream-boundary--\r\n")
	buf.WriteString("Content-Type: audio/mp2t\r\n")
	buf.WriteString("X-If-Encrypt: 0\r\n")
	buf.WriteString("X-Session-Id: " + c.session2 + "\r\n")
	buf.WriteString("Content-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n")
	buf.Write(body)

	_ = c.conn2.SetWriteDeadline(time.Now().Add(core.ConnDeadline))
	_, err = buf.WriteTo(c.conn2)
	return
}
