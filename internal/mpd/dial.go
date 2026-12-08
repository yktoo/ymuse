// Copyright 2026 Dmitry Kann. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

import (
	"context"
	"errors"
	"net"
	"net/textproto"
	"strings"
	"time"
)

// Dialer contains options for connecting to MPD.
type Dialer struct {
	// Password to authenticate with, if not empty
	Password string

	// Timeout is the maximum time a single read from or write to MPD may block. It's an inactivity timeout, not a limit
	// for the whole request, so long responses are fine as long as MPD keeps sending data. Once a timeout occurs, the
	// connection is unusable. Zero means no timeout.
	Timeout time.Duration
}

// Dial connects to MPD listening on address addr (e.g. "127.0.0.1:6600") on network network (e.g. "tcp"), and
// authenticates with d.Password if it's not empty. ctx bounds the whole handshake: connecting, reading the greeting and
// authenticating; once Dial returns, ctx has no effect on the connection.
func (d Dialer) Dial(ctx context.Context, network, addr string) (*Client, error) {
	return d.dial(ctx, network, addr, d.Timeout)
}

// dial connects to MPD and sets the connection's read timeout to readTimeout once connected. The handshake and all
// writes use d.Timeout.
func (d Dialer) dial(ctx context.Context, network, addr string, readTimeout time.Duration) (*Client, error) {
	var nd net.Dialer
	nc, err := nd.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}

	// Abort a blocked handshake by closing the connection once ctx is done
	stop := context.AfterFunc(ctx, func() { _ = nc.Close() })
	c, err := d.handshake(nc)
	if !stop() {
		// ctx is done, and the connection has been or is being closed: report the context's error, even if the
		// handshake has succeeded meanwhile
		_ = nc.Close()
		return nil, ctx.Err()
	}
	if err != nil {
		_ = nc.Close()
		return nil, err
	}
	c.conn.readTimeout = readTimeout
	return c, nil
}

// handshake reads MPD's greeting from a fresh connection and authenticates, if needed
func (d Dialer) handshake(nc net.Conn) (*Client, error) {
	tc := &timeoutConn{Conn: nc, readTimeout: d.Timeout, writeTimeout: d.Timeout}
	c := &Client{conn: tc, text: textproto.NewConn(tc)}

	// Read the greeting
	line, err := c.text.ReadLine()
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(line, "OK MPD ") {
		return nil, textproto.ProtocolError("no greeting")
	}
	c.version = line[7:]

	// Authenticate, if needed
	if d.Password != "" {
		if err := c.Command("password %s", d.Password).OK(); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// timeoutConn is a net.Conn which applies a deadline to every read and write. The timeouts must not change while the
// connection is in use
type timeoutConn struct {
	net.Conn
	readTimeout  time.Duration // 0 means none
	writeTimeout time.Duration // 0 means none
}

func deadline(timeout time.Duration) time.Time {
	if timeout <= 0 {
		return time.Time{}
	}
	return time.Now().Add(timeout)
}

func (c *timeoutConn) Read(b []byte) (int, error) {
	if err := c.Conn.SetReadDeadline(deadline(c.readTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(b)
}

func (c *timeoutConn) Write(b []byte) (int, error) {
	if err := c.Conn.SetWriteDeadline(deadline(c.writeTimeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(b)
}

// IsTimeout reports whether err is caused by an I/O timeout.
func IsTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
