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
	"testing"
	"time"
)

// fakeMPD is a minimal MPD server for connector tests
type fakeMPD struct {
	ln     net.Listener
	silent bool // Whether to accept connections without ever responding
	mu     sync.Mutex
	conns  []net.Conn
}

// newFakeMPD starts a fake MPD server on a random local port
func newFakeMPD(t *testing.T, silent bool) *fakeMPD {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeMPD{ln: ln, silent: silent}
	t.Cleanup(f.kill)
	go f.accept()
	return f
}

func (f *fakeMPD) addr() string {
	return f.ln.Addr().String()
}

func (f *fakeMPD) accept() {
	for {
		conn, err := f.ln.Accept()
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
	_, _ = conn.Write([]byte("OK MPD 0.23.0\n"))
	r := bufio.NewReader(conn)
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		switch {
		case strings.HasPrefix(line, "status"):
			_, _ = conn.Write([]byte("volume: 50\nstate: stop\nOK\n"))
		case strings.HasPrefix(line, "idle"):
			// Block until noidle
		default:
			_, _ = conn.Write([]byte("OK\n"))
		}
	}
}

// kill simulates MPD dying: it stops listening and drops all connections
func (f *fakeMPD) kill() {
	_ = f.ln.Close()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, conn := range f.conns {
		_ = conn.Close()
	}
	f.conns = nil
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
