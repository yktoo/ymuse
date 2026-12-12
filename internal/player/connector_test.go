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
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yktoo/ymuse/internal/mpd"
	"github.com/yktoo/ymuse/internal/mpd/mpdtest"
)

// testHeartbeat is the heartbeat interval of test connectors: short, so that waiting for heartbeats, and for the
// reconnection attempts they trigger, doesn't take long
const testHeartbeat = 50 * time.Millisecond

// heartbeats returns the duration of n heartbeats of a test connector
func heartbeats(n int) time.Duration {
	return time.Duration(n) * testHeartbeat
}

func newTestConnector() *Connector {
	return newTestConnectorWith(func() {}, func() {}, func(string) {})
}

// newTestConnectorWith returns a connector with the given callbacks and the test heartbeat interval
func newTestConnectorWith(onStatusChange func(), onHeartbeat func(), onSubsystemChange func(subsystem string)) *Connector {
	c := NewConnector(onStatusChange, onHeartbeat, onSubsystemChange)
	c.heartbeat = testHeartbeat
	return c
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
	t.Parallel()
	f := mpdtest.New(t)
	c := newTestConnector()
	c.Start("tcp", f.Addr(), "", true)
	mpdtest.Eventually(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })

	mpdtest.Within(t, time.Second, "Stop()", c.Stop)
	if connected, connecting := c.ConnectStatus(); connected || connecting {
		t.Errorf("ConnectStatus() after Stop() = %v, %v, want false, false", connected, connecting)
	}
}

func TestConnector_StopWhileConnectingToUnresponsiveServer(t *testing.T) {
	t.Parallel()
	f := mpdtest.New(t, mpdtest.Silent())
	c := newTestConnector()
	c.Start("tcp", f.Addr(), "", true)
	mpdtest.Eventually(t, 3*time.Second, "connecting", func() bool { _, connecting := c.ConnectStatus(); return connecting })

	// The connector is now stuck waiting for the MPD greeting: Stop() must not wait for it
	mpdtest.Within(t, time.Second, "Stop()", c.Stop)
	if connected, connecting := c.ConnectStatus(); connected || connecting {
		t.Errorf("ConnectStatus() after Stop() = %v, %v, want false, false", connected, connecting)
	}

	// Reconnecting elsewhere must work right away
	f2 := mpdtest.New(t)
	c.Start("tcp", f2.Addr(), "", true)
	mpdtest.Eventually(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })
	mpdtest.Within(t, time.Second, "Stop()", c.Stop)
}

func TestConnector_ConnectTimeout(t *testing.T) {
	t.Parallel()
	f := mpdtest.New(t, mpdtest.Silent())
	c := newTestConnector()
	c.connectTimeout = 200 * time.Millisecond
	c.Start("tcp", f.Addr(), "", false)
	defer c.Stop()

	mpdtest.Eventually(t, 3*time.Second, "connection error", func() bool {
		return strings.Contains(c.Status()["error"], "timed out")
	})
}

func TestConnector_MPDKilled(t *testing.T) {
	t.Parallel()
	f := mpdtest.New(t)
	rec := &subsystemRecorder{}
	c := newTestConnectorWith(func() {}, func() {}, rec.record)
	c.Start("tcp", f.Addr(), "", true)
	defer c.Stop()

	// Wait for the watcher, and make sure it delivers changes
	mpdtest.Eventually(t, 3*time.Second, "watcher", func() bool { return f.IdleCount() > 0 })
	f.Notify("player")
	mpdtest.Eventually(t, 3*time.Second, "subsystem change", func() bool { return rec.count() > 0 })
	if got := rec.take(); len(got) != 1 || got[0] != "player" {
		t.Errorf("subsystem changes = %q, want [player]", got)
	}

	// Kill MPD: the connector must notice that and stay idle, without any further notifications
	f.Kill()
	mpdtest.Eventually(t, 3*time.Second, "connection loss", func() bool { connected, _ := c.ConnectStatus(); return !connected })
	time.Sleep(heartbeats(10))
	if got := rec.take(); len(got) > 0 {
		t.Errorf("got %d subsystem changes after MPD was killed, want none (first: %q)", len(got), got[0])
	}
	if status := c.Status(); status["error"] == "" {
		t.Errorf("Status() after MPD was killed = %v, want an error", status)
	}

	// Bring MPD back: the connector must reconnect and watch again
	f.Restart(t)
	mpdtest.Eventually(t, 5*time.Second, "reconnection", func() bool { connected, _ := c.ConnectStatus(); return connected })
	mpdtest.Eventually(t, 5*time.Second, "watcher", func() bool { return f.IdleCount() > 0 })
	f.Notify("mixer")
	mpdtest.Eventually(t, 3*time.Second, "subsystem change", func() bool { return len(rec.take()) > 0 })
}

func TestConnector_FailedConnectWithoutReconnect(t *testing.T) {
	t.Parallel()
	f := mpdtest.New(t)
	f.Kill()
	var statusChanges atomic.Int32
	c := newTestConnectorWith(func() { statusChanges.Add(1) }, func() {}, func(string) {})
	c.Start("tcp", f.Addr(), "", false)
	defer c.Stop()

	mpdtest.Eventually(t, 3*time.Second, "connection error", func() bool { return c.Status()["error"] != "" })
	// Allow for the status change notification after setting the status
	mpdtest.Eventually(t, time.Second, "status change", func() bool { return statusChanges.Load() >= 2 })
	if connected, connecting := c.ConnectStatus(); connected || connecting {
		t.Errorf("ConnectStatus() after failed connect = %v, %v, want false, false", connected, connecting)
	}
}

func TestConnector_RestartAfterConnectionLost(t *testing.T) {
	t.Parallel()
	f := mpdtest.New(t)
	var beats atomic.Int32
	c := newTestConnectorWith(func() {}, func() { beats.Add(1) }, func(string) {})
	c.Start("tcp", f.Addr(), "", false)
	defer c.Stop()
	mpdtest.Eventually(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })

	// Lose the connection: the connector is now neither connected nor connecting, but still running
	f.Kill()
	mpdtest.Eventually(t, 3*time.Second, "connection loss", func() bool { connected, _ := c.ConnectStatus(); return !connected })

	// Restart it, as MainWindow.connect() does: the previous goroutines must be gone
	c.Stop()
	f.Restart(t)
	c.Start("tcp", f.Addr(), "", false)
	mpdtest.Eventually(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })

	// There's one heartbeat per interval, unless there are leftover connect goroutines, which would double that
	beats.Store(0)
	time.Sleep(heartbeats(20))
	if n := beats.Load(); n > 25 {
		t.Errorf("got %d heartbeats in 20 intervals, want at most 25", n)
	}
}

func TestConnector_StalledMPD(t *testing.T) {
	t.Parallel()
	f := mpdtest.New(t)
	c := newTestConnector()
	c.silenceTimeout = 200 * time.Millisecond
	// A heartbeat could lose the connection before the request below gets to run, if it came before the silence
	// timeout elapsed
	c.heartbeat = 500 * time.Millisecond
	c.Start("tcp", f.Addr(), "", true)
	defer c.Stop()
	mpdtest.Eventually(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })
	mpdtest.Eventually(t, 3*time.Second, "watcher", func() bool { return f.IdleCount() > 0 })

	// MPD stops responding: commands must fail instead of blocking the caller (the UI), and the connection is lost
	f.Stall()
	var err error
	ran := false
	mpdtest.Within(t, time.Second, "IfConnected()", func() {
		c.IfConnected(func(client *mpd.Client) { ran = true; _, err = client.Status() })
	})
	if !ran {
		t.Fatal("IfConnected() didn't run the call: the connection was lost too early")
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("Status() on a stalled MPD error = %v, want a timeout", err)
	}
	mpdtest.Eventually(t, 3*time.Second, "connection loss", func() bool { connected, _ := c.ConnectStatus(); return !connected })
	if status := c.Status(); !strings.Contains(status["error"], "timeout") {
		t.Errorf("Status() after MPD stalled = %v, want a timeout error", status)
	}

	// MPD is back: the connector must reconnect and watch again
	f.Unstall()
	mpdtest.Eventually(t, 5*time.Second, "reconnection", func() bool { connected, _ := c.ConnectStatus(); return connected })
	mpdtest.Eventually(t, 5*time.Second, "watcher", func() bool { return f.IdleCount() > 0 })
}

func TestConnector_ConnectTimeoutAfterGreeting(t *testing.T) {
	t.Parallel()
	// MPD greets, but never responds to commands: the connect timeout must cover the status request too
	f := mpdtest.New(t)
	f.Stall()
	c := newTestConnector()
	c.connectTimeout = 200 * time.Millisecond
	c.Start("tcp", f.Addr(), "", false)
	defer c.Stop()

	mpdtest.Eventually(t, 2*time.Second, "connection error", func() bool {
		return strings.Contains(c.Status()["error"], "timed out")
	})
	if connected, connecting := c.ConnectStatus(); connected || connecting {
		t.Errorf("ConnectStatus() after connect timeout = %v, %v, want false, false", connected, connecting)
	}
}

func TestConnector_StopWhileRequestStalled(t *testing.T) {
	t.Parallel()
	f := mpdtest.New(t)
	c := newTestConnector()
	c.Start("tcp", f.Addr(), "", true)
	mpdtest.Eventually(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })

	// A request to the stalled MPD holds the client lock until it times out (the default command timeout is long):
	// Stop() must not wait for it
	f.Stall()
	// The request fails once Stop() aborts it, which is expected
	go c.IfConnected(func(client *mpd.Client) { _, _ = client.Status() })
	time.Sleep(100 * time.Millisecond)
	mpdtest.Within(t, time.Second, "Stop()", c.Stop)
}

func TestConnector_ReconnectWhileWatcherBusy(t *testing.T) {
	t.Parallel()
	f := mpdtest.New(t)

	// The subsystem change callback blocks while busy is held, keeping the watch goroutine from handling signals
	var busy sync.Mutex
	rec := &subsystemRecorder{}
	c := newTestConnectorWith(func() {}, func() {}, func(subsystem string) {
		busy.Lock()
		defer busy.Unlock()
		rec.record(subsystem)
	})
	c.Start("tcp", f.Addr(), "", true)
	defer c.Stop()
	mpdtest.Eventually(t, 3*time.Second, "watcher", func() bool { return f.IdleCount() > 0 })

	// Lose the connection and reconnect while the watch goroutine is stuck in the callback, so that it only sees the
	// connection loss and the reconnection afterwards
	busy.Lock()
	f.Notify("player")
	_, gen := c.connection()
	f.Kill()
	mpdtest.Eventually(t, 3*time.Second, "connection loss", func() bool { connected, _ := c.ConnectStatus(); return !connected })
	f.Restart(t)
	mpdtest.Eventually(t, 5*time.Second, "reconnection", func() bool { connected, g := c.connection(); return connected && g != gen })
	busy.Unlock()

	// The watcher must be back for the new connection
	mpdtest.Eventually(t, 5*time.Second, "watcher", func() bool { return f.IdleCount() > 0 })
	rec.take()
	f.Notify("mixer")
	mpdtest.Eventually(t, 3*time.Second, "subsystem change", func() bool { return rec.count() > 0 })
}

func TestConnector_NoCallbacksAfterStop(t *testing.T) {
	t.Parallel()
	f := mpdtest.New(t)

	// The first heartbeat callback blocks until released, so that the connector is stopped while it's busy
	var stopped atomic.Bool
	var late atomic.Int32
	inHeartbeat, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	callback := func() {
		if stopped.Load() {
			late.Add(1)
		}
	}
	c := newTestConnectorWith(callback, func() {
		callback()
		once.Do(func() {
			close(inHeartbeat)
			<-release
		})
	}, func(string) { callback() })
	c.Start("tcp", f.Addr(), "", true)
	<-inHeartbeat

	// Stop reports the final status itself; nothing may come after it. Let the heartbeat ticker fire meanwhile, so the
	// old goroutine has a tick to handle once released
	c.Stop()
	stopped.Store(true)
	time.Sleep(heartbeats(3))
	close(release)
	time.Sleep(heartbeats(10))
	if n := late.Load(); n > 0 {
		t.Errorf("got %d callbacks after Stop()", n)
	}
	if status := c.Status(); len(status) > 0 {
		t.Errorf("Status() after Stop() = %v, want empty", status)
	}
}

func TestConnector_WatcherRefused(t *testing.T) {
	t.Parallel()
	// MPD refuses idle, e.g. because its permissions lack "read": the connector must stay connected, report the error
	// and not retry until it reconnects
	f := mpdtest.New(t, mpdtest.Forbid("idle"))
	var statusChanges atomic.Int32
	c := newTestConnectorWith(func() { statusChanges.Add(1) }, func() {}, func(string) {})
	c.watcherRetry, c.watcherMaxRetry = 10*time.Millisecond, 10*time.Millisecond
	c.Start("tcp", f.Addr(), "", true)
	defer c.Stop()

	mpdtest.Eventually(t, 3*time.Second, "watcher error", func() bool { return strings.Contains(c.Status()["error"], "permission") })
	accepts := f.Accepts()
	if connected, _ := c.ConnectStatus(); !connected {
		t.Fatal("not connected")
	}

	// The error persists across heartbeats, and the watcher isn't retried
	time.Sleep(heartbeats(10))
	if status := c.Status(); !strings.Contains(status["error"], "permission") || status["state"] == "" {
		t.Errorf("Status() = %v, want the player state and the watcher error", status)
	}
	if n := f.Accepts() - accepts; n > 0 {
		t.Errorf("watcher retried %d times, want none", n)
	}
	if n := statusChanges.Load(); n != 3 {
		t.Errorf("got %d status changes, want 3: connecting, connected and the watcher error", n)
	}

	// A new connection gets a new attempt, and the error is cleared until it fails too
	_, gen := c.connection()
	f.Kill()
	mpdtest.Eventually(t, 3*time.Second, "connection loss", func() bool { return !strings.Contains(c.Status()["error"], "permission") })
	f.Restart(t)
	mpdtest.Eventually(t, 5*time.Second, "reconnection", func() bool { connected, g := c.connection(); return connected && g != gen })
	mpdtest.Eventually(t, 3*time.Second, "watcher error", func() bool { return strings.Contains(c.Status()["error"], "permission") })
}

func TestConnector_WatcherBackoff(t *testing.T) {
	t.Parallel()
	// MPD has no room for the watcher's connection: retries must back off
	f := mpdtest.New(t, mpdtest.MaxConnections(1))
	c := newTestConnector()
	c.watcherRetry, c.watcherMaxRetry = 10*time.Millisecond, 80*time.Millisecond
	c.Start("tcp", f.Addr(), "", true)
	defer c.Stop()
	mpdtest.Eventually(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })

	// Delays of 10, 20, 40, 80, 80… ms allow about 13 attempts in a second; without backoff there'd be about 100
	accepts := f.Accepts()
	time.Sleep(time.Second)
	n := f.Accepts() - accepts
	if n < 5 || n > 25 {
		t.Errorf("watcher attempted %d connections in 1s, want 5 to 25", n)
	}
	if connected, _ := c.ConnectStatus(); !connected {
		t.Error("not connected")
	}
}

func TestConnector_OutageNotifiesOnlyOnChange(t *testing.T) {
	t.Parallel()
	// While MPD is down and the connector retries each second, the state stays the same: it must be reported once,
	// not on every attempt, as each notification makes the UI redraw everything
	f := mpdtest.New(t)
	var statusChanges atomic.Int32
	c := newTestConnectorWith(func() { statusChanges.Add(1) }, func() {}, func(string) {})
	c.Start("tcp", f.Addr(), "", true)
	defer c.Stop()
	mpdtest.Eventually(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })

	f.Kill()
	mpdtest.Eventually(t, 3*time.Second, "connection loss", func() bool { connected, _ := c.ConnectStatus(); return !connected })

	// Let the first reconnection attempts fail, then count the notifications over the next ones
	time.Sleep(heartbeats(5))
	if _, connecting := c.ConnectStatus(); !connecting {
		t.Fatal("not reconnecting")
	}
	before := statusChanges.Load()
	time.Sleep(heartbeats(20))
	if n := statusChanges.Load() - before; n > 0 {
		t.Errorf("got %d status changes over 20 failing reconnection attempts, want none", n)
	}

	// Coming back is a change
	f.Restart(t)
	mpdtest.Eventually(t, 5*time.Second, "reconnection", func() bool { connected, _ := c.ConnectStatus(); return connected })
	mpdtest.Eventually(t, time.Second, "status change", func() bool { return statusChanges.Load() > before })
}

func TestConnector_AuthFailureStopsRetrying(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, password, wantErr string
	}{
		{"wrong password", "wrong", "incorrect password"},
		{"missing password", "", "permission"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := mpdtest.New(t, mpdtest.Password("secret"))
			var statusChanges atomic.Int32
			c := newTestConnectorWith(func() { statusChanges.Add(1) }, func() {}, func(string) {})
			c.Start("tcp", f.Addr(), tt.password, true)
			defer c.Stop()

			// The connector reports the error and gives up, even though it's supposed to stay connected
			mpdtest.Eventually(t, 3*time.Second, "connection error", func() bool {
				_, connecting := c.ConnectStatus()
				return !connecting && strings.Contains(c.Status()["error"], tt.wantErr)
			})
			accepts, changes := f.Accepts(), statusChanges.Load()
			time.Sleep(heartbeats(20))
			if n := f.Accepts() - accepts; n > 0 {
				t.Errorf("connector retried %d times after MPD refused access, want none", n)
			}
			if n := statusChanges.Load() - changes; n > 0 {
				t.Errorf("got %d status changes after giving up, want none", n)
			}
			if connected, connecting := c.ConnectStatus(); connected || connecting {
				t.Errorf("ConnectStatus() = %v, %v, want false, false", connected, connecting)
			}

			// Correcting the password starts a new session, which connects
			c.Stop()
			c.Start("tcp", f.Addr(), "secret", true)
			mpdtest.Eventually(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })
		})
	}
}

func TestConnector_StatusKeptWhenEventStatusFails(t *testing.T) {
	t.Parallel()
	// If requesting the status after a change fails, the subsystem callback must still see the last known status (or
	// the connection error), not an empty one
	f := mpdtest.New(t)
	var c *Connector
	var mu sync.Mutex
	var seen []mpd.Attrs
	c = newTestConnectorWith(func() {}, func() {}, func(string) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, c.Status())
	})
	c.silenceTimeout = 200 * time.Millisecond
	c.Start("tcp", f.Addr(), "", false)
	defer c.Stop()
	mpdtest.Eventually(t, 3*time.Second, "connection", func() bool { connected, _ := c.ConnectStatus(); return connected })
	mpdtest.Eventually(t, 3*time.Second, "watcher", func() bool { return f.IdleCount() > 0 })

	// The event still reaches the watcher, as idle responses aren't stalled, but the status request then times out
	f.Stall()
	defer f.Unstall()
	f.Notify("player")
	mpdtest.Eventually(t, 3*time.Second, "subsystem change", func() bool { mu.Lock(); defer mu.Unlock(); return len(seen) > 0 })
	mu.Lock()
	defer mu.Unlock()
	if st := seen[0]; st["state"] == "" && st["error"] == "" {
		t.Errorf("Status() in the subsystem callback = %v, want the last known state or an error", st)
	}
}

func TestConnector_ForwardsSubsystems(t *testing.T) {
	t.Parallel()
	// Every subsystem MPD reports reaches the callback, including output, which refreshes the outputs dialog
	f := mpdtest.New(t)
	rec := &subsystemRecorder{}
	c := newTestConnectorWith(func() {}, func() {}, rec.record)
	c.Start("tcp", f.Addr(), "", true)
	defer c.Stop()
	mpdtest.Eventually(t, 3*time.Second, "watcher", func() bool { return f.IdleCount() > 0 })

	for _, subsystem := range []string{"output", "stored_playlist", "database", "options", "mixer"} {
		f.Notify(subsystem)
		mpdtest.Eventually(t, 3*time.Second, subsystem+" change", func() bool { return rec.count() > 0 })
		if got := rec.take(); len(got) != 1 || got[0] != subsystem {
			t.Errorf("subsystem changes = %q, want [%s]", got, subsystem)
		}
		mpdtest.Eventually(t, 3*time.Second, "watcher", func() bool { return f.IdleCount() > 0 })
	}
}

func TestIsProtocolOutdated(t *testing.T) {
	for version, want := range map[string]bool{
		"0.9.0":   true,
		"0.20.22": true,
		"0.21":    false,
		"0.21.0":  false,
		"0.24.0":  false,
		"1.0.0":   false,
		"":        false,
		"unknown": false,
	} {
		if got := isProtocolOutdated(version); got != want {
			t.Errorf("isProtocolOutdated(%q) = %v, want %v", version, got, want)
		}
	}
}
