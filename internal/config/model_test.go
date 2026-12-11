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

package config

import (
	"slices"
	"testing"
)

func TestMpdTrackAttributes(t *testing.T) {
	// Attribute IDs must be contiguous from 0, since they double as list store column indices, followed by the
	// artificial columns
	if got, want := len(MpdTrackAttributes), QueueColumnIcon; got != want {
		t.Errorf("%d attributes known, want %d (all IDs below QueueColumnIcon)", got, want)
	}
	for id, attr := range MpdTrackAttributes {
		if id < 0 || id >= QueueColumnIcon {
			t.Errorf("attribute %q has ID %d outside [0, %d)", attr.LongName, id, QueueColumnIcon)
		}
		if attr.Name == "" || attr.LongName == "" || attr.AttrName == "" {
			t.Errorf("attribute %d has an empty name: %+v", id, attr)
		}
		if attr.XAlign < 0 || attr.XAlign > 1 {
			t.Errorf("attribute %q has XAlign %v outside [0, 1]", attr.LongName, attr.XAlign)
		}
		for _, fb := range attr.FallbackAttrIDs {
			fbAttr, ok := MpdTrackAttributes[fb]
			switch {
			case !ok:
				t.Errorf("attribute %q falls back to unknown attribute %d", attr.LongName, fb)
			case fb == id:
				t.Errorf("attribute %q falls back to itself", attr.LongName)
			case fbAttr.FallbackAttrIDs != nil:
				// Fallbacks are resolved in a single pass in map order, so they must not chain
				t.Errorf("attribute %q falls back to %q, which has fallbacks of its own", attr.LongName, fbAttr.LongName)
			}
		}
	}
}

func TestMpdTrackAttributeIds(t *testing.T) {
	if !slices.IsSorted(MpdTrackAttributeIds) {
		t.Errorf("MpdTrackAttributeIds isn't sorted: %v", MpdTrackAttributeIds)
	}
	if len(MpdTrackAttributeIds) != len(MpdTrackAttributes) {
		t.Errorf("MpdTrackAttributeIds has %d items, want %d", len(MpdTrackAttributeIds), len(MpdTrackAttributes))
	}
	for _, id := range MpdTrackAttributeIds {
		if _, ok := MpdTrackAttributes[id]; !ok {
			t.Errorf("MpdTrackAttributeIds contains unknown attribute %d", id)
		}
	}
}

func TestMpdTrackAttributes_Formatters(t *testing.T) {
	tests := []struct {
		id    int
		value string
		want  string
	}{
		{MTAttrLength, "125.4", "2:05"},
		{MTAttrDirectory, "Rock/Band/01.flac", "Rock/Band"},
		{MTAttrFile, "Rock/Band/01.flac", "01.flac"},
	}
	for _, tt := range tests {
		if got := MpdTrackAttributes[tt.id].Formatter(tt.value); got != tt.want {
			t.Errorf("%s formatter(%q) = %q, want %q", MpdTrackAttributes[tt.id].LongName, tt.value, got, tt.want)
		}
	}
}
