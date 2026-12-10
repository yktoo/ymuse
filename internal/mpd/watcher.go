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
	Event     chan string   // event channel
	Error     chan error    // error channel
	closeErr  error         // Result of closing the connection
	closeOnce sync.Once     // Guards closing the connection
}

// Watch connects to MPD server and watches for changes in subsystems names. If no subsystem is specified, all changes
// are reported. ctx bounds connecting, as with Dial. Waiting for changes never times out, while writes use d.IOTimeout.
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
	}
	go w.watch(names...)
	return w, nil
}

// watch runs idle over and over, reporting the changes, until idle fails or the watcher is closed
func (w *Watcher) watch(names ...string) {
	defer close(w.done)
	defer close(w.Error)
	defer close(w.Event)

	for {
		changed, err := w.conn.idle(names...)

		// If closed, idle failed because Close() closed the connection: there's nothing to report
		select {
		case <-w.exit:
			return
		default:
		}

		// Stop watching on error: the connection is unusable, or MPD refuses idle (e.g. lacking permission), and
		// retrying right away would just spin
		if err != nil {
			select {
			case w.Error <- err:
			case <-w.exit:
			}
			return
		}

		for _, name := range changed {
			select {
			case w.Event <- name:
			case <-w.exit:
				return
			}
		}
	}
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
