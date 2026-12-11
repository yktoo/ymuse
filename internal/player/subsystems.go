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

// uiUpdates lists the parts of the UI to update
type uiUpdates struct {
	library, volume, options, queue, player, outputs bool
}

// subsystemUpdates returns the parts of the UI to update after MPD reports a change in subsystem. browsingPlaylists
// tells whether the library shows the stored playlists, which only then need an update when they change
func subsystemUpdates(subsystem string, browsingPlaylists bool) uiUpdates {
	switch subsystem {
	case "database", "update":
		return uiUpdates{library: true}
	case "mixer":
		return uiUpdates{volume: true}
	case "options":
		return uiUpdates{options: true}
	case "player":
		return uiUpdates{player: true}
	case "playlist":
		// The current track's position may have changed as well
		return uiUpdates{queue: true, player: true}
	case "stored_playlist":
		return uiUpdates{library: browsingPlaylists}
	case "output":
		return uiUpdates{outputs: true}
	}
	return uiUpdates{}
}
