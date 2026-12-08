// Copyright 2013 The GoMPD Authors. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

import (
	"context"
	"sync"
)

// Watcher represents a MPD client connection that can be watched for events.
//
// Changed subsystems are reported via Event, and errors via Error. Once idle fails, the error is reported, the watcher
// stops and both channels are closed. Close() can be called at any time, there's no need to drain the channels before.
type Watcher struct {
	conn      *Client       // client connection to MPD
	exit      chan struct{} // channel closed to ask loop to terminate
	exitOnce  sync.Once     // Guards closing exit
	done      chan struct{} // channel indicating loop has terminated
	names     chan []string // channel to set new subsystems to watch
	Event     chan string   // event channel
	Error     chan error    // error channel
	closeErr  error         // Result of closing the connection
	closeOnce sync.Once     // Guards closing the connection
}

// Watch connects to MPD server and watches for changes in subsystems names. If no subsystem is specified, all changes
// are reported. ctx bounds connecting, as with Dial. Waiting for changes never times out, while writes use d.Timeout.
//
// See https://mpd.readthedocs.io/en/latest/protocol.html#querying-mpd-s-status for valid subsystem names.
func (d Dialer) Watch(ctx context.Context, network, addr string, names ...string) (*Watcher, error) {
	conn, err := d.dial(ctx, network, addr, 0)
	if err != nil {
		return nil, err
	}
	w := &Watcher{
		conn:  conn,
		Event: make(chan string),
		Error: make(chan error),
		done:  make(chan struct{}),
		exit:  make(chan struct{}),
		// Buffer channel to avoid race conditions with noIdle
		names: make(chan []string, 1),
	}
	go w.watch(names...)
	return w, nil
}

func (w *Watcher) watch(names ...string) {
	defer close(w.done)
	defer close(w.Error)
	defer close(w.Event)

	// We can block in two places: idle and sending on Event/Error channels.
	// We need to check w.exit and w.names after each.
	for {
		changed, err := w.conn.idle(names...)
		select {
		case <-w.exit:
			// Close interrupted idle by closing the connection
			return
		case names = <-w.names:
			// Received new subsystems to watch. Ignore results.
			changed = []string{}
			err = nil
		default: // continue
		}

		switch {
		case err != nil:
			select {
			case w.Error <- err:
			case <-w.exit:
				return
			}
			// Stop watching: the connection is unusable, or MPD refuses idle (e.g. lacking permission), and retrying
			// right away would just spin
			return
		default:
			for _, name := range changed {
				select {
				case w.Event <- name:
				case <-w.exit:
					return
				}
			}
		}
		select {
		case <-w.exit:
			return
		case names = <-w.names:
			// If method Subsystems unblocks us from sending on Event/Error
			// channels, the next call to idle should be on the new names.
		default: // continue
		}
	}
}

func (w *Watcher) consume() {
	for {
		select {
		case <-w.done:
			// The watch goroutine is finished, and the channels are closed
			return
		case <-w.Event:
		case err := <-w.Error:
			// Errors pending from before the change are obsolete
			_ = err
		default:
			return
		}
	}
}

// Subsystems interrupts watching current subsystems, consumes all
// outstanding values from Event and Error channels, and then
// changes the subsystems to watch for to names.
func (w *Watcher) Subsystems(names ...string) {
	select {
	case <-w.done:
		// Not watching anymore
		return
	default:
	}
	select {
	case w.names <- names:
	default:
		// A change is pending already: replace it
		select {
		case <-w.names:
		default:
		}
		w.names <- names
	}
	w.consume()
	// If this fails, the connection is unusable, and the watch goroutine reports that once idle fails
	_ = w.conn.noIdle()
}

// Close stops watching and closes the connection to MPD server. Event and Error channels get closed. Close never blocks
// on MPD, and it's safe to call more than once.
func (w *Watcher) Close() error {
	w.exitOnce.Do(func() { close(w.exit) })
	// Closing the connection interrupts a pending idle. Don't send anything to MPD, as the watch goroutine may be
	// writing at the same time
	w.closeOnce.Do(func() { w.closeErr = w.conn.closeConn() })
	<-w.done
	return w.closeErr
}
