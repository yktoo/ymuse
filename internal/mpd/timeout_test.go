// Copyright 2026 Dmitry Kann. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

import (
	"context"
	"errors"
	"net/textproto"
	"testing"
	"time"

	"github.com/yktoo/ymuse/internal/mpd/mpdtest"
)

// within fails the test if fn doesn't return in time
func within(t *testing.T, d time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		fn()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(d):
		t.Fatalf("%s didn't return within %v", what, d)
	}
}

func TestDial_ContextDeadline(t *testing.T) {
	srv := mpdtest.New(t, mpdtest.Silent())
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var err error
	within(t, time.Second, "Dial()", func() { _, err = Dialer{}.Dial(ctx, srv.Network(), srv.Addr()) })
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Dial() error = %v, want %v", err, context.DeadlineExceeded)
	}
}

func TestDial_ContextCancel(t *testing.T) {
	srv := mpdtest.New(t, mpdtest.Silent())
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	var err error
	within(t, time.Second, "Dial()", func() { _, err = Dialer{}.Dial(ctx, srv.Network(), srv.Addr()) })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Dial() error = %v, want %v", err, context.Canceled)
	}
}

func TestDial_IOTimeout(t *testing.T) {
	srv := mpdtest.New(t, mpdtest.Silent())
	var err error
	within(t, time.Second, "Dial()", func() {
		_, err = Dialer{Timeout: 100 * time.Millisecond}.Dial(context.Background(), srv.Network(), srv.Addr())
	})
	if !IsTimeout(err) {
		t.Errorf("Dial() error = %v, want a timeout", err)
	}
}

func TestDial_Password(t *testing.T) {
	srv := mpdtest.New(t, mpdtest.Password("secret"))
	ctx := context.Background()

	// Correct password
	c, err := Dialer{Password: "secret"}.Dial(ctx, srv.Network(), srv.Addr())
	if err != nil {
		t.Fatalf("Dial() with correct password failed: %v", err)
	}
	if _, err := c.Status(); err != nil {
		t.Errorf("Status() after authentication failed: %v", err)
	}
	teardown(c, t)

	// Wrong password
	var mpdErr Error
	if _, err := (Dialer{Password: "wrong"}).Dial(ctx, srv.Network(), srv.Addr()); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorPassword {
		t.Errorf("Dial() with wrong password error = %v, want code %v", err, ErrorPassword)
	}

	// No password
	c, err = Dialer{}.Dial(ctx, srv.Network(), srv.Addr())
	if err != nil {
		t.Fatalf("Dial() without password failed: %v", err)
	}
	defer teardown(c, t)
	if _, err := c.Status(); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorPermission {
		t.Errorf("Status() without password error = %v, want code %v", err, ErrorPermission)
	}
	// An MPD error doesn't break the connection
	if c.Err() != nil {
		t.Errorf("Err() after an MPD error = %v, want nil", c.Err())
	}
}

func TestClient_Timeout(t *testing.T) {
	srv := mpdtest.New(t)
	c, err := Dialer{Timeout: 100 * time.Millisecond}.Dial(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer teardown(c, t)

	srv.Stall()
	within(t, time.Second, "Status()", func() { _, err = c.Status() })
	if !IsTimeout(err) {
		t.Fatalf("Status() on a stalled server error = %v, want a timeout", err)
	}
	if !IsTimeout(c.Err()) {
		t.Errorf("Err() = %v, want a timeout", c.Err())
	}

	// The connection must stay unusable once the server responds again, as the response stream is out of sync
	srv.Unstall()
	if _, err := c.Status(); !IsTimeout(err) {
		t.Errorf("Status() after a timeout error = %v, want the timeout error", err)
	}
	within(t, time.Second, "Close()", func() { err = c.Close() })
	if err != nil {
		t.Errorf("Close() after a timeout error = %v, want nil", err)
	}
	if !IsTimeout(c.Err()) {
		t.Errorf("Err() after Close() = %v, want the original timeout error", c.Err())
	}
}

func TestClient_SlowResponseWithinTimeout(t *testing.T) {
	// The server pauses before every line, and the whole response takes much longer than the timeout
	const delay = 5 * time.Millisecond
	srv := mpdtest.New(t, mpdtest.WriteDelay(delay))
	c, err := Dialer{Timeout: 10 * delay}.Dial(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer teardown(c, t)

	start := time.Now()
	files, err := c.GetFiles()
	if err != nil {
		t.Fatalf("GetFiles() failed: %v", err)
	}
	if elapsed := time.Since(start); elapsed < 20*delay {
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

func TestWatcher_IdleLongerThanTimeout(t *testing.T) {
	srv := mpdtest.New(t)
	w, err := Dialer{Timeout: 50 * time.Millisecond}.Watch(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer teardown(w, t)
	waitIdle(t, srv, 1)
	time.Sleep(200 * time.Millisecond)
	srv.Notify("player")
	wantEvent(t, w, "player")
}

func TestWatcher_CloseStalled(t *testing.T) {
	srv := mpdtest.New(t)
	w, err := Dialer{Timeout: time.Second}.Watch(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	waitIdle(t, srv, 1)

	// Leave an event unread, and make the server unresponsive
	srv.Notify("player")
	srv.Stall()
	within(t, 500*time.Millisecond, "Close()", func() { teardown(w, t) })
	within(t, 500*time.Millisecond, "second Close()", func() { teardown(w, t) })
}

func TestWatcher_ServerKilled(t *testing.T) {
	srv := mpdtest.New(t)
	w, err := Dialer{Timeout: time.Second}.Watch(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer teardown(w, t)
	waitIdle(t, srv, 1)
	srv.Kill()

	// The watcher must report the error, then close both channels
	select {
	case err := <-w.Error:
		if err == nil {
			t.Error("got nil error, want the connection error")
		}
	case <-time.After(time.Second):
		t.Fatal("no error reported after the server was killed")
	}
	within(t, time.Second, "channels closing", func() {
		for range w.Event {
		}
		for range w.Error {
		}
	})
	within(t, 500*time.Millisecond, "Close()", func() { teardown(w, t) })
}

func TestClient_ReadPictureWithoutPicture(t *testing.T) {
	c := localDial(t)
	defer teardown(c, t)

	// MPD responds with a bare OK: that's no picture, and not a reason to drop the connection
	data, err := c.ReadPicture("/file/without-picture")
	if err != nil || len(data) != 0 {
		t.Errorf("ReadPicture() = %v, %v, want empty data and no error", data, err)
	}
	if c.Err() != nil {
		t.Fatalf("Err() after ReadPicture() = %v, want nil", c.Err())
	}
	if _, err := c.Status(); err != nil {
		t.Errorf("Status() after ReadPicture() failed: %v", err)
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

func TestWatcher_SubsystemsAfterServerKilled(t *testing.T) {
	srv := mpdtest.New(t)
	w, err := Dialer{Timeout: time.Second}.Watch(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer teardown(w, t)
	waitIdle(t, srv, 1)
	srv.Kill()
	select {
	case err := <-w.Error:
		if err == nil {
			t.Error("got nil error, want the connection error")
		}
	case <-time.After(time.Second):
		t.Fatal("no error reported after the server was killed")
	}
	within(t, time.Second, "Subsystems()", func() { w.Subsystems("player") })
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
			if !IsTimeout(err) {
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

func TestWatcher_StopsOnMPDError(t *testing.T) {
	// Without the password, MPD refuses idle: the watcher must report it once and stop, rather than spin
	srv := mpdtest.New(t, mpdtest.Password("secret"))
	w, err := Dialer{Timeout: time.Second}.Watch(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer teardown(w, t)

	var mpdErr Error
	select {
	case err := <-w.Error:
		if !errors.As(err, &mpdErr) || mpdErr.Code != ErrorPermission {
			t.Errorf("watcher error = %v, want code %v", err, ErrorPermission)
		}
	case <-time.After(time.Second):
		t.Fatal("no error reported")
	}
	within(t, time.Second, "channels closing", func() {
		for range w.Event {
		}
		for range w.Error {
		}
	})
}

func TestClient_ReadPictureMalformedLength(t *testing.T) {
	for _, uri := range []string{"/file/with/negative-length", "/file/with/huge-length", "/file/with/negative-size"} {
		t.Run(uri, func(t *testing.T) {
			c := localDial(t)
			defer teardown(c, t)

			// The response can't be trusted: it must fail the connection instead of panicking or allocating the
			// announced amount of memory
			data, err := c.ReadPicture(uri)
			var protoErr textproto.ProtocolError
			if !errors.As(err, &protoErr) || data != nil {
				t.Errorf("ReadPicture() = %v, %v, want no data and a protocol error", data, err)
			}
			if c.Err() == nil {
				t.Error("Err() after ReadPicture() = nil, want the connection failed")
			}
		})
	}
}
