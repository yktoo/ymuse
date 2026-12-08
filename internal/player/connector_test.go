/*
 *   Copyright 2026 Dmitry Kann
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package player

import (
	"bufio"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeMPD is a minimal MPD server for connector tests
type fakeMPD struct {
	ln      net.Listener
	silent  bool // Whether to accept connections without ever responding
	mu      sync.Mutex
	conns   []net.Conn
	idlers  map[net.Conn]bool // Connections waiting in idle
	running bool
}

// newFakeMPD starts a fake MPD server on a random local port
func newFakeMPD(t *testing.T, silent bool) *fakeMPD {
	t.Helper()
	f := &fakeMPD{silent: silent}
	f.listen(t, "127.0.0.1:0")
	t.Cleanup(f.kill)
	return f
}

func (f *fakeMPD) listen(t *testing.T, addr string) {
	t.Helper()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.ln, f.idlers, f.running = ln, map[net.Conn]bool{}, true
	f.mu.Unlock()
	go f.accept(ln)
}

func (f *fakeMPD) addr() string {
	return f.ln.Addr().String()
}

func (f *fakeMPD) accept(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns = append(f.conns, conn)
		f.mu.Unlock()
		if !f.silent {
			go f.serve(conn)
		}
	}
}

func (f *fakeMPD) serve(conn net.Conn) {
	f.write(conn, "OK MPD 0.23.0\n")
	r := bufio.NewReader(conn)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		switch {
		case strings.HasPrefix(line, "status"):
			f.write(conn, "volume: 50\nstate: stop\nOK\n")
		case strings.HasPrefix(line, "idle"):
			// Respond on notify() or noidle
			f.mu.Lock()
			f.idlers[conn] = true
			f.mu.Unlock()
		case strings.HasPrefix(line, "noidle"):
			f.mu.Lock()
			delete(f.idlers, conn)
			f.mu.Unlock()
			f.write(conn, "OK\n")
		default:
			f.write(conn, "OK\n")
		}
	}
}

func (f *fakeMPD) write(conn net.Conn, s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _ = conn.Write([]byte(s))
}

// idleCount returns the number of connections waiting in idle
func (f *fakeMPD) idleCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.idlers)
}

// notify reports a change in the given subsystem to all idling clients
func (f *fakeMPD) notify(subsystem string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for conn := range f.idlers {
		_, _ = conn.Write([]byte("changed: " + subsystem + "\nOK\n"))
	}
	clear(f.idlers)
}

// kill simulates MPD dying: it stops listening and drops all connections
func (f *fakeMPD) kill() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.running {
		return
	}
	f.running = false
	_ = f.ln.Close()
	for _, conn := range f.conns {
		_ = conn.Close()
	}
	f.conns = nil
	clear(f.idlers)
}

// restart brings a killed server back on the same address
func (f *fakeMPD) restart(t *testing.T) {
	t.Helper()
	f.listen(t, f.addr())
}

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

// waitFor polls cond until it's true, failing the test after a timeout
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func newTestConnector() *Connector {
	return NewConnector(func() {}, func() {}, func(string) {})
}

// subsystemRecorder collects subsystem change notifications
type subsystemRecorder struct {
	mu         sync.Mutex
	subsystems []string
}

func (r *subsystemRecorder) record(subsystem string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.subsystems = append(r.subsystems, subsystem)
}

func (r *subsystemRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.subsystems)
}

// take returns and resets the recorded notifications
func (r *subsystemRecorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.subsystems
	r.subsystems = nil
	return s
}

func TestConnector_ConnectAndStop(t *testing.T) {
	f := newFakeMPD(t, false)
	c := newTestConnector()
	c.Start("tcp", f.addr(), "", true)
	waitFor(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })

	within(t, time.Second, "Stop()", c.Stop)
	if connected, connecting := c.ConnectStatus(); connected || connecting {
		t.Errorf("ConnectStatus() after Stop() = %v, %v, want false, false", connected, connecting)
	}
}

func TestConnector_StopWhileConnectingToUnresponsiveServer(t *testing.T) {
	f := newFakeMPD(t, true)
	c := newTestConnector()
	c.Start("tcp", f.addr(), "", true)
	waitFor(t, 3*time.Second, "connecting", func() bool { _, connecting := c.ConnectStatus(); return connecting })

	// The connector is now stuck waiting for the MPD greeting: Stop() must not wait for it
	within(t, time.Second, "Stop()", c.Stop)
	if connected, connecting := c.ConnectStatus(); connected || connecting {
		t.Errorf("ConnectStatus() after Stop() = %v, %v, want false, false", connected, connecting)
	}

	// Reconnecting elsewhere must work right away
	f2 := newFakeMPD(t, false)
	c.Start("tcp", f2.addr(), "", true)
	waitFor(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })
	within(t, time.Second, "Stop()", c.Stop)
}

func TestConnector_ConnectTimeout(t *testing.T) {
	defer func(d time.Duration) { mpdConnectTimeout = d }(mpdConnectTimeout)
	mpdConnectTimeout = 200 * time.Millisecond

	f := newFakeMPD(t, true)
	c := newTestConnector()
	c.Start("tcp", f.addr(), "", false)
	defer c.Stop()

	waitFor(t, 3*time.Second, "connection error", func() bool {
		return strings.Contains(c.Status()["error"], "timed out")
	})
}

func TestConnector_MPDKilled(t *testing.T) {
	f := newFakeMPD(t, false)
	rec := &subsystemRecorder{}
	c := NewConnector(func() {}, func() {}, rec.record)
	c.Start("tcp", f.addr(), "", true)
	defer c.Stop()

	// Wait for the watcher, and make sure it delivers changes
	waitFor(t, 3*time.Second, "watcher", func() bool { return f.idleCount() > 0 })
	f.notify("player")
	waitFor(t, 3*time.Second, "subsystem change", func() bool { return rec.count() > 0 })
	if got := rec.take(); len(got) != 1 || got[0] != "player" {
		t.Errorf("subsystem changes = %q, want [player]", got)
	}

	// Kill MPD: the connector must notice that and stay idle, without any further notifications
	f.kill()
	waitFor(t, 3*time.Second, "connection loss", func() bool { connected, _ := c.ConnectStatus(); return !connected })
	time.Sleep(time.Second)
	if got := rec.take(); len(got) > 0 {
		t.Errorf("got %d subsystem changes after MPD was killed, want none (first: %q)", len(got), got[0])
	}
	if status := c.Status(); status["error"] == "" {
		t.Errorf("Status() after MPD was killed = %v, want an error", status)
	}

	// Bring MPD back: the connector must reconnect and watch again
	f.restart(t)
	waitFor(t, 5*time.Second, "reconnection", func() bool { connected, _ := c.ConnectStatus(); return connected })
	waitFor(t, 5*time.Second, "watcher", func() bool { return f.idleCount() > 0 })
	f.notify("mixer")
	waitFor(t, 3*time.Second, "subsystem change", func() bool { return len(rec.take()) > 0 })
}

func TestConnector_FailedConnectWithoutReconnect(t *testing.T) {
	f := newFakeMPD(t, false)
	f.kill()
	var statusChanges atomic.Int32
	c := NewConnector(func() { statusChanges.Add(1) }, func() {}, func(string) {})
	c.Start("tcp", f.addr(), "", false)
	defer c.Stop()

	waitFor(t, 3*time.Second, "connection error", func() bool { return c.Status()["error"] != "" })
	// Allow for the status change notification after setting the status
	waitFor(t, time.Second, "status change", func() bool { return statusChanges.Load() >= 2 })
	if connected, connecting := c.ConnectStatus(); connected || connecting {
		t.Errorf("ConnectStatus() after failed connect = %v, %v, want false, false", connected, connecting)
	}
}

func TestConnector_RestartAfterConnectionLost(t *testing.T) {
	f := newFakeMPD(t, false)
	var heartbeats atomic.Int32
	c := NewConnector(func() {}, func() { heartbeats.Add(1) }, func(string) {})
	c.Start("tcp", f.addr(), "", false)
	defer c.Stop()
	waitFor(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })

	// Lose the connection: the connector is now neither connected nor connecting, but still running
	f.kill()
	waitFor(t, 3*time.Second, "connection loss", func() bool { connected, _ := c.ConnectStatus(); return !connected })

	// Restart it, as MainWindow.connect() does: the previous goroutines must be gone
	c.Stop()
	f.restart(t)
	c.Start("tcp", f.addr(), "", false)
	waitFor(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })

	// There's one heartbeat a second, unless there are leftover connect goroutines
	heartbeats.Store(0)
	time.Sleep(2500 * time.Millisecond)
	if n := heartbeats.Load(); n > 3 {
		t.Errorf("got %d heartbeats in 2.5s, want at most 3", n)
	}
}
