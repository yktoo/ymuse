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

// Pure queue logic, kept apart from the widgets in main-window.go so it can be unit-tested

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/gotk3/gotk3/glib"
	"github.com/yktoo/ymuse/internal/config"
	"github.com/yktoo/ymuse/internal/mpd"
	"github.com/yktoo/ymuse/internal/util"
)

// queueRowValues returns the display values of the track's attributes, keyed by attribute ID: formatted, with
// fallbacks applied, and only non-empty ones
func queueRowValues(a mpd.Attrs) map[int]string {
	values := make(map[int]string)
	for id, mpdAttr := range config.MpdTrackAttributes {
		// Fetch the raw attribute value, if any
		value, ok := a[mpdAttr.AttrName]
		if !ok {
			continue
		}

		// Format the value if needed
		if mpdAttr.Formatter != nil {
			value = mpdAttr.Formatter(value)
		}

		// Only store non-empty values
		if value != "" {
			values[id] = value
		}
	}

	// Check for possible fallbacks once all values are known
	for id, mpdAttr := range config.MpdTrackAttributes {
		// If no value for attribute and there are fallback attributes
		if _, ok := values[id]; !ok && mpdAttr.FallbackAttrIDs != nil {
			// Pick the first available value from fallback list
			for _, fbID := range mpdAttr.FallbackAttrIDs {
				if value, ok := values[fbID]; ok {
					values[id] = value
					break
				}
			}
		}
	}
	return values
}

// queueRowIcon returns the name of the icon for the given queue track
func queueRowIcon(a mpd.Attrs) string {
	if uri, ok := a["file"]; ok && util.IsStreamURI(uri) {
		return "ymuse-stream"
	}
	return "ymuse-audio-file"
}

// queueSummary returns the queue info text for the given number of tracks and total playing time
func queueSummary(count int, totalSecs float64) string {
	var s string
	switch count {
	case 0:
		s = glib.Local("Queue is empty")
	case 1:
		s = glib.Local("One track")
	default:
		s = fmt.Sprintf(glib.Local("%d tracks"), count)
	}

	// Add playing time, if any
	if totalSecs > 0 {
		s += ", " + fmt.Sprintf(glib.Local("playing time %s"), util.FormatSeconds(totalSecs))
	}
	return s
}

// queueRowVisible returns whether a queue row is shown in the search results. substr is the lowercase search
// pattern, text the row's search text made by queueSearchText()
func queueRowVisible(searching bool, substr, text string) bool {
	// Hide all rows unless searching, and show all of them if searching with no search pattern given
	if !searching || substr == "" {
		return searching
	}
	return strings.Contains(text, substr)
}

// queueSearchText returns the text a queue row is searched in, given its values by attribute ID: the lowercase values
// separated by NULs, which a search pattern can't contain, so that a pattern never matches across two values
func queueSearchText(values map[int]string) string {
	var sb strings.Builder
	for _, id := range config.MpdTrackAttributeIds {
		if v := values[id]; v != "" {
			sb.WriteString(strings.ToLower(v))
			sb.WriteByte(0)
		}
	}
	return sb.String()
}

// sortQueueTracks sorts the tracks in place by the given attribute, keeping the order of equal ones. Numeric attributes
// sort by the number their value starts with (a value without one counts as 0), then as strings, so that full dates of
// the same year are ordered too
func sortQueueTracks(attrs []mpd.Attrs, attr *config.MpdTrackAttribute, descending bool) {
	sort.SliceStable(attrs, func(i, j int) bool {
		a, b := attrs[i][attr.AttrName], attrs[j][attr.AttrName]
		if descending {
			a, b = b, a
		}
		if attr.Numeric {
			if an, bn := util.ParseLeadingNumberDef(a, 0), util.ParseLeadingNumberDef(b, 0); an != bn {
				return an < bn
			}
		}
		return a < b
	})
}

// reorderTarget returns the queue position to move the track at oldPos to, after its row was dropped at dropPos in a
// list store holding rowCount rows. A drop adds a copy of the row before the original is removed, so rowCount is one
// more than the number of tracks. move is false when the track stays where it is
func reorderTarget(oldPos, dropPos, rowCount int) (newPos int, move bool) {
	switch {
	// Dropped beyond the last track: move to the end
	case dropPos >= rowCount-1:
		newPos = rowCount - 2

	// Dropped further down: the track first disappears from oldPos, so everything after it shifts up by one
	case dropPos > oldPos:
		newPos = dropPos - 1

	default:
		newPos = dropPos
	}
	return newPos, newPos != oldPos && newPos >= 0
}

// errQueueChanged is returned by queueSavePlan when the selection refers to tracks the queue no longer has
var errQueueChanged = errors.New("the queue has changed")

// playlistCommand is a stored playlist command for saving the queue: remove the playlist, save the whole queue into
// it, or add a track to it
type playlistCommand struct {
	op  string // "rm", "save" or "playlistadd"
	uri string // The track to add, for playlistadd
}

// queueSavePlan returns the commands that save the queue into a stored playlist. queue is the queue as MPD has it now;
// selected holds the positions of the tracks selected in the UI, used when selOnly is set. An existing playlist
// (isNew false) is replaced if replace is set, otherwise appended to. It returns errQueueChanged if a selected position
// is beyond the queue, which happens when the queue has shrunk since the UI showed it
func queueSavePlan(queue []mpd.Attrs, selected []int, isNew, replace, selOnly bool) ([]playlistCommand, error) {
	var cmds []playlistCommand
	if !isNew && replace {
		cmds = append(cmds, playlistCommand{op: "rm"})
	}
	switch {
	case selOnly:
		for _, idx := range selected {
			if idx < 0 || idx >= len(queue) {
				return nil, errQueueChanged
			}
			cmds = append(cmds, playlistCommand{op: "playlistadd", uri: queue[idx]["file"]})
		}
	case replace:
		cmds = append(cmds, playlistCommand{op: "save"})
	default:
		for _, a := range queue {
			cmds = append(cmds, playlistCommand{op: "playlistadd", uri: a["file"]})
		}
	}
	return cmds, nil
}
