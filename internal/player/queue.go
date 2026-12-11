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
// pattern, value returns the row's value for the given attribute ID
func queueRowVisible(searching bool, substr string, value func(attrID int) string) bool {
	// Hide all rows unless searching, and show all of them if searching with no search pattern given
	if !searching || substr == "" {
		return searching
	}

	// Scan all known columns in the row for a case-insensitive match
	for _, id := range config.MpdTrackAttributeIds {
		if s := value(id); s != "" && strings.Contains(strings.ToLower(s), substr) {
			return true
		}
	}
	return false
}

// sortQueueTracks sorts the tracks in place by the given attribute, keeping the order of equal ones
func sortQueueTracks(attrs []mpd.Attrs, attr *config.MpdTrackAttribute, descending bool) {
	sort.SliceStable(attrs, func(i, j int) bool {
		a, b := attrs[i][attr.AttrName], attrs[j][attr.AttrName]
		if attr.Numeric {
			an, bn := util.ParseFloatDef(a, 0), util.ParseFloatDef(b, 0)
			if descending {
				return bn < an
			}
			return an < bn
		}
		if descending {
			return b < a
		}
		return a < b
	})
}
