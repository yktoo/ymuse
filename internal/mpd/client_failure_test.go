// Copyright 2026 Dmitry Kann. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

import (
	"context"
	"errors"
	"net/textproto"
	"os"
	"testing"
	"time"

	"github.com/yktoo/ymuse/internal/mpd/mpdtest"
)

func TestClient_Timeout(t *testing.T) {
	srv := mpdtest.New(t)
	c, err := Dialer{Timeout: 100 * time.Millisecond}.Dial(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer teardown(c, t)

	srv.Stall()
	within(t, time.Second, "Status()", func() { _, err = c.Status() })
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("Status() on a stalled server error = %v, want a timeout", err)
	}
	if !errors.Is(c.Err(), os.ErrDeadlineExceeded) {
		t.Errorf("Err() = %v, want a timeout", c.Err())
	}

	// The connection must stay unusable once the server responds again, as the response stream is out of sync
	srv.Unstall()
	if _, err := c.Status(); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("Status() after a timeout error = %v, want the timeout error", err)
	}
	within(t, time.Second, "Close()", func() { err = c.Close() })
	if err != nil {
		t.Errorf("Close() after a timeout error = %v, want nil", err)
	}
	if !errors.Is(c.Err(), os.ErrDeadlineExceeded) {
		t.Errorf("Err() after Close() = %v, want the original timeout error", c.Err())
	}
}

func TestClient_SlowResponseWithinTimeout(t *testing.T) {
	// The server pauses before every line, and the whole response (101 lines) takes much longer than the timeout. The
	// timeout is 20 times the delay, so that a stall on a loaded machine doesn't make it expire
	const delay = 10 * time.Millisecond
	const timeout = 20 * delay
	srv := mpdtest.New(t, mpdtest.WriteDelay(delay))
	c, err := Dialer{Timeout: timeout}.Dial(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer teardown(c, t)

	start := time.Now()
	files, err := c.GetFiles()
	if err != nil {
		t.Fatalf("GetFiles() failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 2*timeout {
		t.Fatalf("GetFiles() took %v, the test needs it to exceed the timeout", elapsed)
	}
	if len(files) != 100 {
		t.Errorf("GetFiles() returned %d files, want 100", len(files))
	}
}

func TestClient_Close(t *testing.T) {
	c := localDial(t)
	if err := c.Close(); err != nil {
		t.Errorf("Close() = %v, want nil", err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("second Close() = %v, want nil", err)
	}
	if _, err := c.Status(); !errors.Is(err, ErrClosed) {
		t.Errorf("Status() after Close() error = %v, want %v", err, ErrClosed)
	}
}

func TestClient_ConcurrentCommandLists(t *testing.T) {
	c := localDial(t)
	defer teardown(c, t)

	// Requests made by other goroutines must not end up inside a command list
	stop := make(chan struct{})
	errs := make(chan error, 3)
	for range 3 {
		go func() {
			for {
				select {
				case <-stop:
					errs <- nil
					return
				default:
				}
				if _, err := c.Status(); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	for i := range 200 {
		cl := c.BeginCommandList()
		cl.Clear()
		cl.Add("song0001.ogg")
		cl.Add("song0002.ogg")
		cl.Ping()
		if err := cl.End(); err != nil {
			close(stop)
			t.Fatalf("command list %d failed: %v", i, err)
		}
	}
	close(stop)
	for range 3 {
		if err := <-errs; err != nil {
			t.Errorf("concurrent Status() failed: %v", err)
		}
	}
}

func TestClient_QueuedRequestGetsFirstError(t *testing.T) {
	srv := mpdtest.New(t)
	c, err := Dialer{Timeout: 100 * time.Millisecond}.Dial(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer teardown(c, t)

	// Two concurrent requests to a stalled server: the second one is queued behind the first one, which times out and
	// closes the connection. Both must report the timeout
	srv.Stall()
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := c.Status()
			errs <- err
		}()
	}
	for range 2 {
		select {
		case err := <-errs:
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("Status() error = %v, want a timeout", err)
			}
		case <-time.After(time.Second):
			t.Fatal("Status() didn't return in time")
		}
	}
}

func TestClient_CloseDuringCommandLists(t *testing.T) {
	c := localDial(t)
	done := make(chan error)
	go func() {
		for {
			cl := c.BeginCommandList()
			cl.Ping()
			cl.Ping()
			if err := cl.End(); err != nil {
				done <- err
				return
			}
		}
	}()
	time.Sleep(50 * time.Millisecond)
	if err := c.Close(); err != nil {
		t.Errorf("Close() = %v, want nil", err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Error("command list after Close() succeeded, want an error")
		}
	case <-time.After(time.Second):
		t.Fatal("command lists didn't stop after Close()")
	}
}

func TestClient_UnexpectedResponseKeepsConnection(t *testing.T) {
	tests := map[string]func(c *Client) error{
		"Update with a bad job ID": func(c *Client) error { _, err := c.Update("bad-job-id"); return err },
		"Update without job ID":    func(c *Client) error { _, err := c.Update("no-job-id"); return err },
		"Rescan with a bad job ID": func(c *Client) error { _, err := c.Rescan("bad-job-id"); return err },
		"AddID with a bad ID":      func(c *Client) error { _, err := c.AddID("song-with-bad-id", -1); return err },
		"AddID without ID":         func(c *Client) error { _, err := c.AddID("song-without-id", -1); return err },
		"command list with a bad ID": func(c *Client) error {
			// The responses after the bad one must be read too
			cl := c.BeginCommandList()
			cl.AddID("song-with-bad-id", -1)
			id := cl.AddID("song0001.ogg", -1)
			st := cl.Status()
			err := cl.End()
			if v, e := id.Value(); e != nil || v < 0 {
				t.Errorf("ID promise after the bad one = %v, %v, want an ID", v, e)
			}
			if a, e := st.Value(); e != nil || a["state"] == "" {
				t.Errorf("Status promise after the bad ID = %v, %v, want a status", a, e)
			}
			return err
		},
	}
	for name, fn := range tests {
		t.Run(name, func(t *testing.T) {
			c := localDial(t)
			defer teardown(c, t)

			// The response was read in full: it's an error, but not one that breaks the connection
			err := fn(c)
			var protoErr textproto.ProtocolError
			if err == nil || errors.As(err, &protoErr) {
				t.Errorf("error = %v, want a non-protocol error", err)
			}
			if c.Err() != nil {
				t.Fatalf("Err() = %v, want nil", c.Err())
			}
			if status, err := c.Status(); err != nil || status["state"] == "" {
				t.Errorf("Status() afterwards = %v, %v, want a status", status, err)
			}
		})
	}
}
