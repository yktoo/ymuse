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

import "testing"

func TestSubsystemUpdates(t *testing.T) {
	tests := []struct {
		subsystem         string
		browsingPlaylists bool
		want              uiUpdates
	}{
		{"database", false, uiUpdates{library: true}},
		{"update", false, uiUpdates{library: true}},
		{"mixer", false, uiUpdates{volume: true}},
		{"options", false, uiUpdates{options: true}},
		{"player", false, uiUpdates{player: true}},
		{"playlist", false, uiUpdates{queue: true, player: true}},
		{"stored_playlist", false, uiUpdates{}},
		{"stored_playlist", true, uiUpdates{library: true}},
		{"output", false, uiUpdates{outputs: true}},
		{"sticker", true, uiUpdates{}},
		{"", false, uiUpdates{}},
	}
	for _, tt := range tests {
		if got := subsystemUpdates(tt.subsystem, tt.browsingPlaylists); got != tt.want {
			t.Errorf("subsystemUpdates(%q, %v) = %+v, want %+v", tt.subsystem, tt.browsingPlaylists, got, tt.want)
		}
	}
}
