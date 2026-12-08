// Copyright 2009 The GoMPD Authors. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

// Package mpd provides the client side interface to MPD (Music Player Daemon).
// The protocol reference can be found at https://mpd.readthedocs.io/en/latest/protocol.html
//
// The package is forked from github.com/fhs/gompd/v2 v2.3.0 and is maintained as part of Ymuse. Unlike the original,
// connections are made with a Dialer, which supports a context for dialing and an I/O timeout for every request.
package mpd
