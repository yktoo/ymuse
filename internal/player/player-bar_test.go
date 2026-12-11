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
	"testing"

	"github.com/yktoo/ymuse/internal/mpd"
)

func TestPlayerActionsFor(t *testing.T) {
	all := playerActions{previous: true, next: true, stop: true, playPause: true, seek: true, options: true}
	tests := []struct {
		connected bool
		state     string
		want      playerActions
	}{
		{false, "", playerActions{}},
		{false, "play", playerActions{}},
		{true, "play", all},
		{true, "pause", playerActions{previous: true, next: true, stop: true, playPause: true, options: true}},
		{true, "stop", playerActions{stop: true, playPause: true, options: true}},
		{true, "", playerActions{previous: true, next: true, stop: true, playPause: true, options: true}},
	}
	for _, tt := range tests {
		if got := playerActionsFor(tt.connected, tt.state); got != tt.want {
			t.Errorf("playerActionsFor(%v, %q) = %+v, want %+v", tt.connected, tt.state, got, tt.want)
		}
	}
}

func TestSeekBar(t *testing.T) {
	tests := []struct {
		name         string
		connected    bool
		status       mpd.Attrs
		wantSeekable bool
		wantLower    float64
		wantMarkup   string
	}{
		{"not connected", false, mpd.Attrs{"elapsed": "10", "duration": "100"}, false, -1, ""},
		{"stopped", true, mpd.Attrs{"state": "stop"}, false, -1, ""},
		{"track", true, mpd.Attrs{"elapsed": "61.5", "duration": "200.25"}, true, 0, "<big>1:01</big> / 3:20"},
		{"start of a track", true, mpd.Attrs{"elapsed": "0", "duration": "200"}, true, 0, "<big>0:00</big> / 3:20"},
		{"stream without a duration", true, mpd.Attrs{"elapsed": "30"}, false, -1, "<big>0:30</big>"},
		{"position beyond the length", true, mpd.Attrs{"elapsed": "210", "duration": "200"}, false, -1, "<big>3:30</big>"},
		{"zero length", true, mpd.Attrs{"elapsed": "0", "duration": "0"}, true, 0, "<big>0:00</big> / 0:00"},
		{"garbage", true, mpd.Attrs{"elapsed": "x", "duration": "y"}, false, -1, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bar := seekBarFor(tt.connected, tt.status)
			if bar.seekable() != tt.wantSeekable || bar.lower() != tt.wantLower || bar.markup() != tt.wantMarkup {
				t.Errorf("seekBarFor() = %+v: seekable %v, lower %v, markup %q; want %v, %v, %q",
					bar, bar.seekable(), bar.lower(), bar.markup(), tt.wantSeekable, tt.wantLower, tt.wantMarkup)
			}
		})
	}

	// While the user drags the slider, the label follows the slider
	if got := (seekBar{length: 200, position: 50}).markup(); got != "<big>0:50</big> / 3:20" {
		t.Errorf("markup() while dragging = %q", got)
	}
}
