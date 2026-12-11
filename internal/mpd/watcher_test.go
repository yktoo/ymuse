// Copyright 2013 The GoMPD Authors. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/yktoo/ymuse/internal/mpd/mpdtest"
)

// watch returns a new watcher of the given subsystems, connected to the server
func watch(t *testing.T, srv *mpdtest.Server, names ...string) *Watcher {
	t.Helper()
	w, err := testDialer.Watch(context.Background(), srv.Network(), srv.Addr(), names...)
	if err != nil {
		t.Fatalf("Watch(%q) failed: %v", srv.Addr(), err)
	}
	return w
}

// waitIdle waits until the given number of connections idle on the server
func waitIdle(t *testing.T, srv *mpdtest.Server, n int) {
	t.Helper()
	mpdtest.Eventually(t, 3*time.Second, fmt.Sprintf("%d idle connections", n), func() bool { return srv.IdleCount() == n })
}

// wantEvent waits for an event from the watcher and checks it
func wantEvent(t *testing.T, w *Watcher, want string) {
	t.Helper()
	select {
	case subsystem := <-w.Event:
		if subsystem != want {
			t.Fatalf("event = %q, want %q", subsystem, want)
		}
	case err := <-w.Error:
		t.Fatalf("watcher failed: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for %q event", want)
	}
}

func TestWatcher(t *testing.T) {
	t.Parallel()
	c, srv := newClient(t)
	defer teardown(c, t)
	for _, file := range libraryFiles(t, c, 10) {
		if err := c.Add(file); err != nil {
			t.Fatalf("Add() failed: %v", err)
		}
	}

	// Only the watched subsystems are reported
	w := watch(t, srv, "playlist")
	defer teardown(w, t)
	waitIdle(t, srv, 1)

	if err := c.Play(-1); err != nil { // player change, not watched
		t.Fatalf("Play() failed: %v", err)
	}
	if err := c.Delete(5, -1); err != nil { // playlist change
		t.Fatalf("Delete() failed: %v", err)
	}
	wantEvent(t, w, "playlist")
}

func TestWatcher_Notify(t *testing.T) {
	t.Parallel()
	srv := mpdtest.New(t)
	w := watch(t, srv)
	defer teardown(w, t)
	for _, name := range []string{"mixer", "options", "database"} {
		waitIdle(t, srv, 1)
		srv.Notify(name)
		wantEvent(t, w, name)
	}
}

func TestWatcher_IdleLongerThanTimeout(t *testing.T) {
	t.Parallel()
	srv := mpdtest.New(t)
	w, err := Dialer{IOTimeout: 50 * time.Millisecond}.Watch(context.Background(), srv.Network(), srv.Addr())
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
	t.Parallel()
	srv := mpdtest.New(t)
	w, err := Dialer{IOTimeout: time.Second}.Watch(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	waitIdle(t, srv, 1)

	// Leave an event unread, and make the server unresponsive
	srv.Notify("player")
	srv.Stall()
	mpdtest.Within(t, 500*time.Millisecond, "Close()", func() { teardown(w, t) })
	mpdtest.Within(t, 500*time.Millisecond, "second Close()", func() { teardown(w, t) })
}

func TestWatcher_ServerKilled(t *testing.T) {
	t.Parallel()
	srv := mpdtest.New(t)
	w, err := Dialer{IOTimeout: time.Second}.Watch(context.Background(), srv.Network(), srv.Addr())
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
	mpdtest.Within(t, time.Second, "channels closing", func() {
		for range w.Event {
		}
		for range w.Error {
		}
	})
	mpdtest.Within(t, 500*time.Millisecond, "Close()", func() { teardown(w, t) })
}

func TestWatcher_StopsOnMPDError(t *testing.T) {
	t.Parallel()
	// Without the password, MPD refuses idle: the watcher must report it once and stop, rather than spin
	srv := mpdtest.New(t, mpdtest.Password("secret"))
	w, err := Dialer{IOTimeout: time.Second}.Watch(context.Background(), srv.Network(), srv.Addr())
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
	mpdtest.Within(t, time.Second, "channels closing", func() {
		for range w.Event {
		}
		for range w.Error {
		}
	})
}

func TestWatcher_ChangesWhileNotIdling(t *testing.T) {
	t.Parallel()
	srv := mpdtest.New(t)
	w := watch(t, srv)
	defer teardown(w, t)

	// Whichever change ends the idle, the other one must be reported by the next idle, not lost
	waitIdle(t, srv, 1)
	srv.Notify("player")
	srv.Notify("mixer")
	got := map[string]bool{}
	for range 2 {
		select {
		case subsystem := <-w.Event:
			got[subsystem] = true
		case err := <-w.Error:
			t.Fatalf("watcher failed: %v", err)
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for events, got %v", got)
		}
	}
	if !got["player"] || !got["mixer"] {
		t.Errorf("events = %v, want player and mixer", got)
	}
}

func TestIdle_ReportsPendingChanges(t *testing.T) {
	t.Parallel()
	c, srv := newClient(t)
	defer teardown(c, t)

	// Changes made before idle are reported at once, all in one response. The unsubscribed ones are cleared too
	srv.Notify("mixer")
	srv.Notify("options")
	srv.Notify("player")
	got, err := c.idle("player", "mixer")
	if err != nil || len(got) != 2 || got[0] != "player" || got[1] != "mixer" {
		t.Fatalf("idle(player, mixer) = %q, %v, want [player mixer]", got, err)
	}
	srv.Notify("database")
	if got, err := c.idle(); err != nil || len(got) != 1 || got[0] != "database" {
		t.Errorf("idle() = %q, %v, want [database]", got, err)
	}
}
