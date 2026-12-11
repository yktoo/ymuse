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
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/yktoo/ymuse/internal/config"
	"github.com/yktoo/ymuse/internal/mpd"
)

func TestMoveColumn(t *testing.T) {
	cols := func() []queueCol { return []queueCol{{id: 1}, {id: 2}, {id: 3}} }
	ids := func(cs []queueCol) (r []int) {
		for _, c := range cs {
			r = append(r, c.id)
		}
		return
	}
	tests := []struct {
		name    string
		index   int
		up      bool
		want    int
		wantIDs []int
	}{
		{"up", 1, true, 0, []int{2, 1, 3}},
		{"down", 1, false, 2, []int{1, 3, 2}},
		{"first up", 0, true, -1, []int{1, 2, 3}},
		{"last down", 2, false, -1, []int{1, 2, 3}},
		{"no selection", -1, false, -1, []int{1, 2, 3}},
		{"beyond the list", 3, true, -1, []int{1, 2, 3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cs := cols()
			if got := moveColumn(cs, tt.index, tt.up); got != tt.want || !slices.Equal(ids(cs), tt.wantIDs) {
				t.Errorf("moveColumn(%d, %v) = %d, columns %v; want %d, %v", tt.index, tt.up, got, ids(cs), tt.want, tt.wantIDs)
			}
		})
	}
}

func TestSelectedColumnSpecs(t *testing.T) {
	cols := []queueCol{{selected: true, id: 3, width: 50}, {id: 1, width: 10}, {selected: true, id: 2}}
	want := []config.ColumnSpec{{ID: 3, Width: 50}, {ID: 2}}
	if got := selectedColumnSpecs(cols); !slices.Equal(got, want) {
		t.Errorf("selectedColumnSpecs() = %v, want %v", got, want)
	}
	if got := selectedColumnSpecs([]queueCol{{id: 1}}); got != nil {
		t.Errorf("selectedColumnSpecs() with nothing selected = %v, want nil", got)
	}
}

func TestOutputLabel(t *testing.T) {
	tests := []struct {
		name, plugin, want string
	}{
		{"Speakers", "alsa", "Speakers <i>(alsa)</i>"},
		{"Speakers & Sub", "pulse", "Speakers &amp; Sub <i>(pulse)</i>"},
		{`<b>"Loud"</b>`, "pipe", "&lt;b&gt;&#34;Loud&#34;&lt;/b&gt; <i>(pipe)</i>"},
		{"", "", " <i>()</i>"},
	}
	for _, tt := range tests {
		got := outputLabel(mpd.Attrs{"outputname": tt.name, "plugin": tt.plugin})
		if got != tt.want {
			t.Errorf("outputLabel(%q, %q) = %q, want %q", tt.name, tt.plugin, got, tt.want)
		}
		// Pango markup is XML: it must be well-formed, or GTK shows an empty label
		dec := xml.NewDecoder(strings.NewReader("<markup>" + got + "</markup>"))
		for {
			if _, err := dec.Token(); err != nil {
				if !errors.Is(err, io.EOF) {
					t.Errorf("outputLabel(%q) = %q isn't well-formed: %v", tt.name, got, err)
				}
				break
			}
		}
	}
}
