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

// Pure logic of the player bar, kept apart from the widgets in main-window.go so it can be unit-tested

import (
	"fmt"

	"github.com/yktoo/ymuse/internal/mpd"
	"github.com/yktoo/ymuse/internal/util"
)

// playerActions tells which player actions are enabled
type playerActions struct {
	previous, next  bool // Skipping tracks needs a current track
	stop, playPause bool
	seek            bool // Seeking backward or forward needs a playing track
	options         bool // Random, repeat and consume
}

// playerActionsFor returns the player actions enabled with the given connection status and MPD player state
func playerActionsFor(connected bool, state string) playerActions {
	return playerActions{
		previous:  connected && state != "stop",
		next:      connected && state != "stop",
		stop:      connected,
		playPause: connected,
		seek:      connected && state == "play",
		options:   connected,
	}
}

// seekBar is the state of the player's seek bar. length and position are in seconds, and -1 if unknown
type seekBar struct {
	length, position float64
}

// seekBarFor returns the seek bar for the given connection status and MPD status
func seekBarFor(connected bool, status mpd.Attrs) seekBar {
	if !connected {
		return seekBar{length: -1, position: -1}
	}
	return seekBar{length: util.ParseFloatDef(status["duration"], -1), position: util.ParseFloatDef(status["elapsed"], -1)}
}

// seekable tells whether the position can be changed: the track has a position within a known length, unlike a
// stream without a duration
func (s seekBar) seekable() bool {
	return s.position >= 0 && s.length >= s.position
}

// lower returns the lower bound of the seek bar's adjustment: 0 if seekable, -1 otherwise
func (s seekBar) lower() float64 {
	if s.seekable() {
		return 0
	}
	return -1
}

// markup returns the position label: empty without a position, the position alone without a usable length
func (s seekBar) markup() string {
	if s.position < 0 {
		return ""
	}
	text := fmt.Sprintf("<big>%s</big>", util.FormatSeconds(s.position))
	if s.seekable() {
		text += " / " + util.FormatSeconds(s.length)
	}
	return text
}
