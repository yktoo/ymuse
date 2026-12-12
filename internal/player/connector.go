/*
 *   Copyright 2020 Dmitry Kann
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
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yktoo/ymuse/internal/mpd"
)

const (
	mpdHeartbeatInterval    = time.Second      // Default interval between connection checks and heartbeat notifications, which is also the delay between attempts to reconnect
	mpdConnectTimeout       = 5 * time.Second  // Default max. time allowed for establishing a connection to MPD
	mpdSilenceTimeout       = 30 * time.Second // Default max. time MPD may stay silent while a command is executed, before the connection is considered lost. It limits each read and write, not a whole command
	mpdWatcherRetryDelay    = 3 * time.Second  // Delay before first re-attempt to watch MPD after a failure, doubling with each further failure
	mpdWatcherMaxRetryDelay = time.Minute      // Default max. delay between attempts to watch MPD

	// Minimum MPD protocol version for all the main functions to work. Library search needs MPD 0.21.2, but MPD 0.21
	// through 0.21.3 all announce protocol version 0.21.0, so they can't be told apart
	mpdMinProtocolMajor = 0
	mpdMinProtocolMinor = 21
)

// session holds the parameters of one connector run, from Start() to Stop()
type session struct {
	ctx             context.Context // Context cancelled by Stop()
	network         string          // MPD network
	address         string          // MPD address
	password        string          // MPD password
	stayConnected   bool            // Whether a connection is supposed to be kept alive
	authFailed      bool            // Whether MPD has rejected the password or refused access: retrying can't help
	heartbeat       time.Duration   // Copy of Connector.heartbeat
	connectTimeout  time.Duration   // Copy of Connector.connectTimeout
	silenceTimeout  time.Duration   // Copy of Connector.silenceTimeout
	watcherRetry    time.Duration   // Copy of Connector.watcherRetry
	watcherMaxRetry time.Duration   // Copy of Connector.watcherMaxRetry

	chConnect     chan bool     // Connector's connect channel
	chWatcherSync chan struct{} // Signals the watcher to match the connection state, see syncWatcher()
}

// dialer returns an MPD dialer for the session
func (s *session) dialer() mpd.Dialer {
	return mpd.Dialer{Password: s.password, IOTimeout: s.silenceTimeout}
}

// notify calls the callback fn, unless session s has been stopped: Stop() reports the final state itself. The session
// may still be stopped right after the check, so a callback can come late, but only just
func (s *session) notify(fn func()) {
	if s.ctx.Err() == nil {
		fn()
	}
}

// syncWatcher signals the watcher to (re)start or stop, so that it matches the current connection. Signals coalesce and
// never block: the watcher reads the connection state when it handles one, so it only needs to know that the state may
// have changed, not how
func (s *session) syncWatcher() {
	select {
	case s.chWatcherSync <- struct{}{}:
	default:
	}
}

// withConnectTimeout calls fn with a context that expires after the session's connect timeout or once the session is
// stopped. A connect timeout is reported as an error mentioning it
func (s *session) withConnectTimeout[T any](fn func(ctx context.Context) (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(s.ctx, s.connectTimeout)
	defer cancel()
	v, err := fn(ctx)
	if errors.Is(err, context.DeadlineExceeded) && s.ctx.Err() == nil {
		err = fmt.Errorf("connection timed out after %v", s.connectTimeout)
	}
	return v, err
}

// connState is what a status change notification reports: whether MPD is connected or being connected to, and the
// error in the MPD status, if any
type connState struct {
	connected  bool
	connecting bool
	err        string
}

// Connector encapsulates functionality for connecting to MPD and watch for its changes
type Connector struct {
	mpdClient           *mpd.Client // MPD client instance
	mpdClientConnecting bool        // Whether MPD connection is being established
	mpdClientGen        uint64      // Incremented with each new mpdClient, so the watcher can tell connections apart
	watcherErr          string      // Why MPD refuses to report changes over mpdClient's connection, if it does
	mpdClientMutex      sync.RWMutex

	// abortHandle is a copy of mpdClient for Stop() to abort it without the mutex, which may be held by a goroutine
	// waiting for MPD. Nothing else uses it. It's only changed together with mpdClient, under the mutex, so the two are
	// equal whenever the mutex is free
	abortHandle atomic.Pointer[mpd.Client]

	mpdStatus      mpd.Attrs // Last reported MPD status
	mpdStatusMutex sync.RWMutex

	cancel context.CancelFunc // Cancels the context of the running connector and watcher goroutines, nil if not started

	// Heartbeat interval and timeouts for the next Start(): see mpdHeartbeatInterval, mpdConnectTimeout and
	// mpdSilenceTimeout. Each session gets a copy, so that changing them doesn't affect the goroutines of a previous
	// session that haven't quit yet
	heartbeat      time.Duration
	connectTimeout time.Duration
	silenceTimeout time.Duration

	// Watcher retry delays for the next Start()
	watcherRetry    time.Duration
	watcherMaxRetry time.Duration

	notified      connState  // Connection state last reported to onStatusChange
	notifiedMutex sync.Mutex // Guards notified, and serialises status change notifications

	onStatusChange    func()                 // Callback for connection status change notifications
	onHeartbeat       func()                 // Callback for periodic message notifications
	onSubsystemChange func(subsystem string) // Callback for subsystem change notifications
}

// NewConnector creates and returns a new Connector instance
func NewConnector(onStatusChange func(), onHeartbeat func(), onSubsystemChange func(subsystem string)) *Connector {
	return &Connector{
		mpdStatus:         mpd.Attrs{},
		heartbeat:         mpdHeartbeatInterval,
		connectTimeout:    mpdConnectTimeout,
		silenceTimeout:    mpdSilenceTimeout,
		watcherRetry:      mpdWatcherRetryDelay,
		watcherMaxRetry:   mpdWatcherMaxRetryDelay,
		onStatusChange:    onStatusChange,
		onHeartbeat:       onHeartbeat,
		onSubsystemChange: onSubsystemChange,
	}
}

// Start initialises the connector
// stayConnected: whether the connection must be automatically re-established when lost
func (c *Connector) Start(mpdNetwork, mpdAddress, mpdPassword string, stayConnected bool) {
	// Make sure the previous goroutines, if any, are gone
	c.Stop()

	// The goroutines run until the session's context is cancelled by Stop(). Each run gets its own session, so that
	// goroutines of a previous run that haven't quit yet don't interfere
	s := &session{
		network:         mpdNetwork,
		address:         mpdAddress,
		password:        mpdPassword,
		stayConnected:   stayConnected,
		heartbeat:       c.heartbeat,
		connectTimeout:  c.connectTimeout,
		silenceTimeout:  c.silenceTimeout,
		watcherRetry:    c.watcherRetry,
		watcherMaxRetry: c.watcherMaxRetry,
		chConnect:       make(chan bool),
		chWatcherSync:   make(chan struct{}, 1),
	}
	s.ctx, c.cancel = context.WithCancel(context.Background())

	// Start the connect goroutine
	go c.connect(s)

	// Start the watch goroutine
	go c.watch(s)

	c.startConnecting(s)
}

// Status returns the last known MPD status
func (c *Connector) Status() mpd.Attrs {
	c.mpdStatusMutex.RLock()
	defer c.mpdStatusMutex.RUnlock()
	return c.mpdStatus
}

// Stop signals the connector to shut down
func (c *Connector) Stop() {
	// Ignore if not started. Mind that the connector's goroutines may be running while it's neither connected nor
	// connecting, e.g. after the connection is lost
	if c.cancel == nil {
		return
	}

	// Quit connector and watcher. This doesn't wait for them, as they may be busy talking to MPD
	c.cancel()
	c.cancel = nil

	// Drop the connection to MPD, if any. Abort it before locking the mutex: requests in progress hold the mutex, and
	// aborting makes them fail right away instead of when they time out. This doesn't say goodbye to MPD, which would
	// have to wait for those requests too
	if client := c.abortHandle.Load(); client != nil {
		log.Debug("Disconnect from MPD")
		errCheck(client.Abort(), "Abort() failed")
	}

	// abortHandle and mpdClient are set together under the mutex, and no client is published once the session is
	// cancelled, so the client aborted above is the one cleared here, if any
	c.mpdClientMutex.Lock()
	c.mpdClientConnecting = false
	c.mpdClient = nil
	c.abortHandle.Store(nil)
	c.mpdClientMutex.Unlock()

	// Reset the status
	c.resetStatus()

	// Notify the callback, which reports the final state even if it's unchanged
	c.notifiedMutex.Lock()
	c.notified = connState{}
	c.notifiedMutex.Unlock()
	c.onStatusChange()
}

// GetPlaylists queries and returns a slice of playlist names available in MPD
func (c *Connector) GetPlaylists() []string {
	// Fetch the list of playlists
	var attrs []mpd.Attrs
	var err error
	c.IfConnected(func(client *mpd.Client) {
		attrs, err = client.ListPlaylists()
	})
	if errCheck(err, "ListPlaylists() failed") {
		return nil
	}

	// Convert attrs to a slice of strings
	names := make([]string, len(attrs))
	for i, a := range attrs {
		names[i] = a["playlist"]
	}

	// Sort the list by name
	sort.Strings(names)
	return names
}

// IfConnected runs MPD client code if there's a connection with MPD
func (c *Connector) IfConnected(funcIfConnected func(client *mpd.Client)) {
	c.mpdClientMutex.RLock()
	defer c.mpdClientMutex.RUnlock()
	if c.mpdClient != nil {
		funcIfConnected(c.mpdClient)
	}
}

// ConnectStatus returns whether there's a connection with MPD and whether it's being established
func (c *Connector) ConnectStatus() (bool, bool) {
	c.mpdClientMutex.RLock()
	defer c.mpdClientMutex.RUnlock()
	return c.mpdClient != nil, c.mpdClientConnecting
}

// connection returns whether there's a connection with MPD and, if so, its generation number
func (c *Connector) connection() (bool, uint64) {
	c.mpdClientMutex.RLock()
	defer c.mpdClientMutex.RUnlock()
	return c.mpdClient != nil, c.mpdClientGen
}

// setWatcherError records err as the reason MPD refuses to report changes over the connection with generation gen.
// Returns false if that connection is gone meanwhile
func (c *Connector) setWatcherError(gen uint64, err error) bool {
	c.mpdClientMutex.Lock()
	defer c.mpdClientMutex.Unlock()
	if c.mpdClient == nil || c.mpdClientGen != gen {
		return false
	}
	c.watcherErr = fmt.Sprintf("MPD doesn't report changes: %v", err)
	return true
}

// watcherError returns why MPD refuses to report changes over the current connection, or an empty string
func (c *Connector) watcherError() string {
	c.mpdClientMutex.RLock()
	defer c.mpdClientMutex.RUnlock()
	return c.watcherErr
}

// resetStatus clears the MPD status
func (c *Connector) resetStatus() {
	c.mpdStatusMutex.Lock()
	defer c.mpdStatusMutex.Unlock()
	c.mpdStatus = mpd.Attrs{}
}

// setStatus sets the MPD status found by session s, unless the session has been stopped. Stop() cancels the session
// before it resets the status, so checking under the mutex makes sure a late update can't overwrite the reset. Unless
// attrs report an error already, the watcher's error, if any, is added to them
func (c *Connector) setStatus(s *session, attrs mpd.Attrs) {
	if _, ok := attrs["error"]; !ok {
		if err := c.watcherError(); err != "" {
			attrs["error"] = err
		}
	}
	c.mpdStatusMutex.Lock()
	defer c.mpdStatusMutex.Unlock()
	if s.ctx.Err() == nil {
		c.mpdStatus = attrs
	}
}

// notifyStatusChange calls onStatusChange if the connection state has changed since the last call, unless session s
// has been stopped. Without that check, failing reconnection attempts would make the UI redraw everything each second
func (c *Connector) notifyStatusChange(s *session) {
	s.notify(func() {
		c.notifiedMutex.Lock()
		defer c.notifiedMutex.Unlock()
		connected, connecting := c.ConnectStatus()
		state := connState{connected, connecting, c.Status()["error"]}
		if state != c.notified {
			c.notified = state
			c.onStatusChange()
		}
	})
}

// startConnecting signals the connector to initiate connection process
func (c *Connector) startConnecting(s *session) {
	sendAsync(s.ctx, s.chConnect, true)
}

// sendAsync sends v to ch in the background, giving up once ctx is cancelled
func sendAsync[T any](ctx context.Context, ch chan<- T, v T) {
	go func() {
		select {
		case ch <- v:
		case <-ctx.Done():
		}
	}()
}

// connect maintains MPD connection and invokes callbacks until the session is stopped
func (c *Connector) connect(s *session) {
	log.Debug("connect()")
	var heartbeatTicker = time.NewTicker(s.heartbeat)
	defer heartbeatTicker.Stop()
	for {
		select {
		// Request to connect
		case <-s.chConnect:
			c.tryConnect(s)

		// Heartbeat tick: check the connection, and re-attempt connecting if needed, but not more frequently than
		// once in a heartbeat
		case <-heartbeatTicker.C:
			if !c.checkConnection(s) && s.stayConnected && !s.authFailed {
				c.startConnecting(s)
			}
			s.notify(c.onHeartbeat)

		// Request to quit
		case <-s.ctx.Done():
			return
		}
	}
}

// dial establishes a new connection to MPD and validates it by requesting MPD status
func (c *Connector) dial(s *session) (*mpd.Client, mpd.Attrs, error) {
	type result struct {
		client *mpd.Client
		status mpd.Attrs
	}
	r, err := s.withConnectTimeout(func(ctx context.Context) (result, error) {
		client, err := s.dialer().Dial(ctx, s.network, s.address)
		if err != nil {
			return result{}, fmt.Errorf("failed to Dial: %w", err)
		}

		// The connect timeout and stopping the connector also apply to the status request
		stop := context.AfterFunc(ctx, func() { _ = client.Abort() })
		status, err := client.Status()
		if !stop() {
			_ = client.Abort()
			return result{}, fmt.Errorf("failed to obtain Status after dial: %w", ctx.Err())
		}
		if err != nil {
			// Disconnect since we're not "fully connected"
			errCheck(client.Close(), "dial(): Close() failed")
			return result{}, fmt.Errorf("failed to obtain Status after dial: %w", err)
		}
		return result{client, status}, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return r.client, r.status, nil
}

// tryConnect establishes a connection to MPD, unless there's one already, in which case it only checks it
func (c *Connector) tryConnect(s *session) {
	if connected, _ := c.ConnectStatus(); connected {
		c.checkConnection(s)
		return
	}

	// Set the connecting flag, and notify the callback we're about to connect
	c.mpdClientMutex.Lock()
	c.mpdClientConnecting = true
	c.mpdClientMutex.Unlock()
	c.notifyStatusChange(s)

	// Try to connect
	log.Debugf("Connecting to MPD (network=%v, address=%v)", s.network, s.address)
	client, status, err := c.dial(s)

	// If the connector has been stopped meanwhile, there's nothing to report
	if s.ctx.Err() != nil {
		if client != nil {
			errCheck(client.Close(), "tryConnect(): Close() failed")
		}
		return
	}

	if errCheck(err, "Failed to connect to MPD") {
		// Unless connecting is retried on the next heartbeat, it's over. Retrying is pointless if MPD has rejected the
		// password or refused access, until the user changes the settings, which starts a new session
		if isAuthError(err) {
			s.authFailed = true
		}
		if !s.stayConnected || s.authFailed {
			c.mpdClientMutex.Lock()
			c.mpdClientConnecting = false
			c.mpdClientMutex.Unlock()
		}
		c.setStatus(s, mpd.Attrs{"error": err.Error()})
		c.notifyStatusChange(s)
		return
	}

	// Save the client connection, unless the connector has been stopped meanwhile (Stop() cancels the context before
	// it locks the mutex)
	c.mpdClientMutex.Lock()
	if s.ctx.Err() != nil {
		c.mpdClientMutex.Unlock()
		errCheck(client.Close(), "tryConnect(): Close() failed")
		return
	}
	c.mpdClientConnecting = false
	c.mpdClient = client
	c.mpdClientGen++
	c.watcherErr = ""
	c.abortHandle.Store(client)
	c.mpdClientMutex.Unlock()
	log.Infof("Successfully connected to MPD (protocol version %s)", client.Version())
	if isProtocolOutdated(client.Version()) {
		log.Warningf(
			"MPD protocol version %s is older than %d.%d: some functions, such as library search, won't work",
			client.Version(), mpdMinProtocolMajor, mpdMinProtocolMinor)
	}

	// Start the watcher, and report the new status
	s.syncWatcher()
	c.setStatus(s, status)
	c.notifyStatusChange(s)
}

// checkConnection validates the connection to MPD, if any, by requesting MPD status, and drops the connection if it's
// lost. Returns whether there's a connection
func (c *Connector) checkConnection(s *session) bool {
	var err error
	var wasConnected, connected bool
	status := mpd.Attrs{}
	c.IfConnected(func(client *mpd.Client) {
		wasConnected = true
		if status, err = client.Status(); err == nil {
			connected = true
		} else {
			err = fmt.Errorf("failed to obtain Status: %v", err)
		}
	})

	// Without a connection, keep the status: it holds the error of the last connection attempt, if any. Clearing it
	// would make the error blink once a second while reconnecting
	if !wasConnected {
		return false
	}

	// Connection lost
	if !connected {
		log.Warning("Connection to MPD lost")

		// Remove client connection, unless the connector has been stopped meanwhile (and maybe restarted)
		c.mpdClientMutex.Lock()
		if s.ctx.Err() != nil {
			c.mpdClientMutex.Unlock()
			return false
		}
		lostClient := c.mpdClient
		c.mpdClientConnecting = false
		c.mpdClient = nil
		c.watcherErr = ""
		c.abortHandle.Store(nil)
		c.mpdClientMutex.Unlock()

		// Release the connection. It's already unusable, so ignore any error
		_ = lostClient.Close()

		// Suspend the watcher
		s.syncWatcher()
	}

	// On error, replace status with the error info
	if errCheck(err, "Failed to connect to MPD") {
		status = mpd.Attrs{"error": err.Error()}
	}

	// Store the (updated) status, and notify the callback if the connection is lost
	c.setStatus(s, status)
	if !connected {
		c.notifyStatusChange(s)
	}
	return connected
}

// watch starts watching MPD subsystem changes, until the session is stopped
func (c *Connector) watch(s *session) {
	log.Debug("watch()")
	var rewatchTimer *time.Timer
	var eventChannel chan string
	var errorChannel chan error
	var mpdWatcher *mpd.Watcher
	var mpdWatcherGen uint64      // Generation of the connection mpdWatcher was started for
	var mpdWatcherStart time.Time // When mpdWatcher was started
	var mpdWatcherWorked bool     // Whether mpdWatcher has reported any change

	// State of watching the connection with generation syncGen
	var syncGen uint64
	retryDelay := s.watcherRetry // Delay before the next retry
	refused := false             // Whether MPD refuses to report changes, so retrying is pointless until reconnected

	// stopWatcher kills the reconnection timer and closes the watcher connection, if any
	stopWatcher := func() {
		if rewatchTimer != nil {
			rewatchTimer.Stop()
			rewatchTimer = nil
		}
		if mpdWatcher != nil {
			log.Debug("Stop watcher")
			closeWatcher(mpdWatcher)
			mpdWatcher = nil
		}
		// Stop receiving from the watcher's channels: once closed, they'd be always ready, making the loop spin
		eventChannel, errorChannel = nil, nil
	}

	// scheduleRewatch schedules a new attempt to watch MPD, backing off on repeated failures
	scheduleRewatch := func() {
		log.Debugf("Retry watching MPD in %v", retryDelay)
		rewatchTimer = time.AfterFunc(retryDelay, s.syncWatcher)
		retryDelay = min(2*retryDelay, s.watcherMaxRetry)
	}

	// watcherFailed handles the failure of the running watcher
	watcherFailed := func(err error) {
		// A watcher that has worked for a while failed for a new reason, so the backoff starts over
		if mpdWatcherWorked || time.Since(mpdWatcherStart) >= s.watcherMaxRetry {
			retryDelay = s.watcherRetry
		}
		gen := mpdWatcherGen
		stopWatcher()

		// If MPD refuses idle, don't retry until reconnected, and tell the user
		if isPermissionError(err) {
			log.Warning("MPD refuses to report changes, not watching it:", err)
			refused = true
			if c.setWatcherError(gen, err) {
				c.setStatus(s, maps.Clone(c.Status()))
				c.notifyStatusChange(s)
			}
			return
		}
		if err != nil {
			log.Warning("MPD watcher failed, restarting it:", err)
		} else {
			log.Warning("MPD watcher quit, restarting it")
		}
		scheduleRewatch()
	}

	for {
		select {
		// The connection may have changed: make the watcher match it. This compares states instead of acting on
		// separate start and suspend signals, which could be handled in the wrong order
		case <-s.chWatcherSync:
			connected, gen := c.connection()

			// A new connection starts over
			if gen != syncGen {
				syncGen, retryDelay, refused = gen, s.watcherRetry, false
			}

			// A pending retry is superseded by this sync. Also drop the watcher if there's no connection, or it was
			// started for an earlier one: it may be dead without knowing it
			if !connected || mpdWatcher != nil && mpdWatcherGen != gen {
				stopWatcher()
			} else if rewatchTimer != nil {
				rewatchTimer.Stop()
				rewatchTimer = nil
			}
			if !connected || mpdWatcher != nil || refused {
				continue
			}

			log.Debug("Start watcher")
			watcher, err := s.withConnectTimeout(func(ctx context.Context) (*mpd.Watcher, error) {
				return s.dialer().Watch(ctx, s.network, s.address)
			})

			// Quit if the connector has been stopped meanwhile
			if s.ctx.Err() != nil {
				if watcher != nil {
					closeWatcher(watcher)
				}
				return
			}

			// Failed to connect: schedule a retry
			if err != nil {
				log.Warning("Failed to watch MPD:", err)
				scheduleRewatch()
				continue
			}

			// Connection succeeded. If the MPD connection has changed meanwhile, the sync signal is already pending
			mpdWatcher, mpdWatcherGen, mpdWatcherStart, mpdWatcherWorked = watcher, gen, time.Now(), false
			eventChannel = watcher.Event
			errorChannel = watcher.Error

		// Watcher's event
		case subsystem, ok := <-eventChannel:
			// The watcher has quit: its error is reported via errorChannel, which we may have missed
			if !ok {
				watcherFailed(nil)
				continue
			}
			mpdWatcherWorked = true

			// Update the MPD status if there's a connection. If the request fails, keep the last known status rather
			// than leave the UI without any until the next heartbeat, which also notices if the connection is lost
			c.IfConnected(func(client *mpd.Client) {
				if status, err := client.Status(); !errCheck(err, "watch(): Status() failed") {
					c.setStatus(s, status)
				}
			})

			// Notify the callback
			s.notify(func() { c.onSubsystemChange(subsystem) })

		// Watcher's error. Close the watcher and retry later, as the connection may be unusable. If it's lost for good,
		// the heartbeat will stop the watcher
		case err := <-errorChannel:
			watcherFailed(err)

		// Request to quit
		case <-s.ctx.Done():
			stopWatcher()
			return
		}
	}
}

// closeWatcher closes the given MPD watcher. This never blocks on MPD
func closeWatcher(w *mpd.Watcher) {
	errCheck(w.Close(), "mpdWatcher.Close() failed")
}

// isAuthError returns whether err is MPD rejecting the password, or refusing a command for lack of permission, which
// happens without a password when one is required
func isAuthError(err error) bool {
	var mpdErr mpd.Error
	return errors.As(err, &mpdErr) && (mpdErr.Code == mpd.ErrorPassword || mpdErr.Code == mpd.ErrorPermission)
}

// isPermissionError returns whether err is MPD refusing a command for lack of permission
func isPermissionError(err error) bool {
	var mpdErr mpd.Error
	return errors.As(err, &mpdErr) && mpdErr.Code == mpd.ErrorPermission
}

// isProtocolOutdated returns whether the given MPD protocol version, as announced in MPD's greeting, is older than the
// minimum Ymuse needs. A version that can't be parsed isn't considered outdated
func isProtocolOutdated(version string) bool {
	var major, minor int
	if _, err := fmt.Sscanf(version, "%d.%d", &major, &minor); err != nil {
		return false
	}
	return major < mpdMinProtocolMajor || major == mpdMinProtocolMajor && minor < mpdMinProtocolMinor
}
