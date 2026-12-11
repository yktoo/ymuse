// Copyright 2026 Dmitry Kann. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

import (
	"context"
	"errors"
	"os"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	srv := mpdtest.New(t, mpdtest.Silent())
	var err error
	within(t, time.Second, "Dial()", func() {
		_, err = Dialer{IOTimeout: 100 * time.Millisecond}.Dial(context.Background(), srv.Network(), srv.Addr())
	})
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("Dial() error = %v, want a timeout", err)
	}
}

func TestDial_Password(t *testing.T) {
	t.Parallel()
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
