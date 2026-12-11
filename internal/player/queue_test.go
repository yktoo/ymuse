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
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/yktoo/ymuse/internal/config"
	"github.com/yktoo/ymuse/internal/mpd"
)

func TestQueueListStoreColumns(t *testing.T) {
	// The QueueListStore columns in player.glade must match the attribute IDs and the artificial column indices
	var doc struct {
		Objects []struct {
			Class   string `xml:"class,attr"`
			ID      string `xml:"id,attr"`
			Columns []struct {
				Type string `xml:"type,attr"`
			} `xml:"columns>column"`
		} `xml:"object"`
	}
	if err := xml.Unmarshal([]byte(playerGlade), &doc); err != nil {
		t.Fatalf("failed to parse player.glade: %v", err)
	}

	var types []string
	for _, o := range doc.Objects {
		if o.ID == "QueueListStore" {
			for _, c := range o.Columns {
				types = append(types, c.Type)
			}
		}
	}
	want := map[int]string{
		config.QueueColumnIcon:       "gchararray",
		config.QueueColumnFontWeight: "guint",
		config.QueueColumnBgColor:    "gchararray",
		config.QueueColumnVisible:    "gboolean",
	}
	for id := range config.MpdTrackAttributes {
		want[id] = "gchararray"
	}
	if len(types) != len(want) {
		t.Fatalf("QueueListStore has %d columns, want %d", len(types), len(want))
	}
	for i, typ := range types {
		if typ != want[i] {
			t.Errorf("QueueListStore column %d has type %s, want %s", i, typ, want[i])
		}
	}
}

func TestQueueRowValues(t *testing.T) {
	tests := []struct {
		name  string
		attrs mpd.Attrs
		want  map[int]string
	}{
		{
			name: "tagged track",
			attrs: mpd.Attrs{
				"file": "Jazz/Miles/01 So What.flac", "Title": "So What", "Artist": "Miles Davis",
				"duration": "562.1", "Pos": "3", "Last-Modified": "2020-01-01",
			},
			want: map[int]string{
				config.MTAttrPath:      "Jazz/Miles/01 So What.flac",
				config.MTAttrDirectory: "Jazz/Miles",
				config.MTAttrFile:      "01 So What.flac",
				config.MTAttrTrack:     "So What",
				config.MTAttrArtist:    "Miles Davis",
				config.MTAttrLength:    "9:22",
				config.MTAttrPos:       "3",
			},
		},
		{
			name:  "stream falls back to name",
			attrs: mpd.Attrs{"file": "http://radio/stream", "Name": "Radio One"},
			want: map[int]string{
				config.MTAttrPath:      "http://radio/stream",
				config.MTAttrDirectory: "http://radio",
				config.MTAttrFile:      "stream",
				config.MTAttrName:      "Radio One",
				config.MTAttrTrack:     "Radio One",
			},
		},
		{
			name:  "untagged file falls back to path, empty values are dropped",
			attrs: mpd.Attrs{"file": "a/b.flac", "Title": "", "Artist": ""},
			want: map[int]string{
				config.MTAttrPath:      "a/b.flac",
				config.MTAttrDirectory: "a",
				config.MTAttrFile:      "b.flac",
				config.MTAttrTrack:     "a/b.flac",
			},
		},
		{name: "nothing", attrs: mpd.Attrs{}, want: map[int]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := queueRowValues(tt.attrs); !maps.Equal(got, tt.want) {
				t.Errorf("queueRowValues() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestQueueRowIcon(t *testing.T) {
	tests := []struct {
		attrs mpd.Attrs
		want  string
	}{
		{mpd.Attrs{"file": "a/b.flac"}, "ymuse-audio-file"},
		{mpd.Attrs{"file": "https://radio/stream"}, "ymuse-stream"},
		{mpd.Attrs{}, "ymuse-audio-file"},
	}
	for _, tt := range tests {
		if got := queueRowIcon(tt.attrs); got != tt.want {
			t.Errorf("queueRowIcon(%v) = %q, want %q", tt.attrs, got, tt.want)
		}
	}
}

func TestQueueSummary(t *testing.T) {
	tests := []struct {
		count     int
		totalSecs float64
		want      string
	}{
		{0, 0, "Queue is empty"},
		{1, 0, "One track"},
		{1, 61, "One track, playing time 1:01"},
		{12, 3725, "12 tracks, playing time 1:02:05"},
	}
	for _, tt := range tests {
		if got := queueSummary(tt.count, tt.totalSecs); got != tt.want {
			t.Errorf("queueSummary(%d, %v) = %q, want %q", tt.count, tt.totalSecs, got, tt.want)
		}
	}
}

func TestQueueRowVisible(t *testing.T) {
	row := map[int]string{
		config.MTAttrArtist: "Miles Davis",
		config.MTAttrTrack:  "So What",
		config.MTAttrYear:   "1959",
	}
	text := queueSearchText(row)

	tests := []struct {
		name      string
		searching bool
		substr    string
		want      bool
	}{
		{"not searching", false, "", false},
		{"not searching, pattern ignored", false, "miles", false},
		{"searching, empty pattern", true, "", true},
		{"match in one column", true, "miles", true},
		{"match in another column", true, "so wh", true},
		{"numeric match", true, "195", true},
		{"no match", true, "coltrane", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := queueRowVisible(tt.searching, tt.substr, text); got != tt.want {
				t.Errorf("queueRowVisible(%v, %q) = %v, want %v", tt.searching, tt.substr, got, tt.want)
			}
		})
	}

	// The match is case-insensitive on the row side; the pattern is expected in lowercase
	if !queueRowVisible(true, "davis", queueSearchText(map[int]string{config.MTAttrArtist: "MILES DAVIS"})) {
		t.Error("queueRowVisible() is case-sensitive")
	}

	// Rows without any values never match a pattern
	if queueRowVisible(true, "x", queueSearchText(nil)) {
		t.Error("queueRowVisible() matched an empty row")
	}

	// A pattern doesn't match across two values, whichever comes first
	two := queueSearchText(map[int]string{config.MTAttrArtist: "ab", config.MTAttrYear: "cd"})
	if queueRowVisible(true, "bc", two) || queueRowVisible(true, "da", two) {
		t.Error("queueRowVisible() matched across two values")
	}
}

func TestSortQueueTracks(t *testing.T) {
	// Tracks named by Id, so the resulting order is easy to compare
	tracks := func() []mpd.Attrs {
		return []mpd.Attrs{
			{"Id": "1", "Artist": "beta", "Track": "10"},
			{"Id": "2", "Artist": "Alpha", "Track": "9"},
			{"Id": "3", "Track": "x"}, // Missing artist, non-numeric track number
			{"Id": "4", "Artist": "alpha", "Track": "9"},
			{"Id": "5", "Artist": "beta", "Track": "1.5"},
		}
	}
	ids := func(attrs []mpd.Attrs) string {
		var s []string
		for _, a := range attrs {
			s = append(s, a["Id"])
		}
		return strings.Join(s, ",")
	}
	artist, number := config.MpdTrackAttributes[config.MTAttrArtist], config.MpdTrackAttributes[config.MTAttrNumber]

	tests := []struct {
		name       string
		attr       *config.MpdTrackAttribute
		descending bool
		want       string
	}{
		// Strings sort bytewise ("Alpha" < "alpha"), missing values first; equal ones keep their order
		{"string ascending", &artist, false, "3,2,4,1,5"},
		{"string descending", &artist, true, "1,5,4,2,3"},
		// Numbers sort numerically (not "10" < "9"), values not starting with a number count as 0
		{"numeric ascending", &number, false, "3,5,2,4,1"},
		{"numeric descending", &number, true, "1,2,4,5,3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			attrs := tracks()
			sortQueueTracks(attrs, tt.attr, tt.descending)
			if got := ids(attrs); got != tt.want {
				t.Errorf("sorted Ids = %s, want %s", got, tt.want)
			}
		})
	}

	// Numeric tags often hold more than a number: they sort by the number they start with, then as strings
	year, disc := config.MpdTrackAttributes[config.MTAttrYear], config.MpdTrackAttributes[config.MTAttrDisc]
	for _, tt := range []struct {
		name       string
		attr       *config.MpdTrackAttribute
		values     []string
		descending bool
		want       string
	}{
		// MPD reports a full date in Date if the file has one
		{"dates and years", &year, []string{"1980-07-25", "1979", "1980", "", "1980-01-01", "2001-05"}, false, "4,2,3,5,1,6"},
		{"dates and years descending", &year, []string{"1980-07-25", "1979", "1980", "", "1980-01-01", "2001-05"}, true, "6,1,5,3,2,4"},
		// Disc 10 comes after disc 2, and a disc may be given as "3/12"
		{"discs", &disc, []string{"10", "2", "1", "3/12", "x"}, false, "5,3,2,4,1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var attrs []mpd.Attrs
			for i, v := range tt.values {
				a := mpd.Attrs{"Id": strconv.Itoa(i + 1)}
				if v != "" {
					a[tt.attr.AttrName] = v
				}
				attrs = append(attrs, a)
			}
			sortQueueTracks(attrs, tt.attr, tt.descending)
			if got := ids(attrs); got != tt.want {
				t.Errorf("sorted Ids = %s, want %s", got, tt.want)
			}
		})
	}

	// Sorting an empty queue is fine
	sortQueueTracks(nil, &artist, false)

	// Sorting twice is stable
	attrs := tracks()
	sortQueueTracks(attrs, &number, false)
	once := slices.Clone(attrs)
	sortQueueTracks(attrs, &number, false)
	if ids(attrs) != ids(once) {
		t.Errorf("second sort changed the order: %s, then %s", ids(once), ids(attrs))
	}
}

func TestReorderTarget(t *testing.T) {
	// A queue of 5 tracks: while a dropped row is copied, the store holds 6 rows
	tests := []struct {
		name                  string
		oldPos, dropPos, rows int
		wantPos               int
		wantMove              bool
	}{
		{"drop in place", 2, 2, 6, 2, false},
		{"drop just below itself", 2, 3, 6, 2, false},
		{"move down", 0, 3, 6, 2, true},
		{"move down by one", 1, 3, 6, 2, true},
		{"move up", 3, 1, 6, 1, true},
		{"move to the top", 4, 0, 6, 0, true},
		{"drop past the end", 1, 5, 6, 4, true},
		{"drop past the end of the last track", 4, 5, 6, 4, false},
		{"drop beyond the rows", 0, 9, 6, 4, true},
		{"single track", 0, 1, 2, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotPos, gotMove := reorderTarget(tt.oldPos, tt.dropPos, tt.rows)
			if gotMove != tt.wantMove || (tt.wantMove && gotPos != tt.wantPos) {
				t.Errorf("reorderTarget(%d, %d, %d) = %d, %v, want %d, %v",
					tt.oldPos, tt.dropPos, tt.rows, gotPos, gotMove, tt.wantPos, tt.wantMove)
			}
		})
	}
}

func TestQueueSavePlan(t *testing.T) {
	queue := []mpd.Attrs{{"file": "a.flac"}, {"file": "b.flac"}, {"file": "c.flac"}}
	rm, save := playlistCommand{op: "rm"}, playlistCommand{op: "save"}
	add := func(uri string) playlistCommand { return playlistCommand{op: "playlistadd", uri: uri} }
	tests := []struct {
		name                    string
		queue                   []mpd.Attrs
		selected                []int
		isNew, replace, selOnly bool
		want                    []playlistCommand
		wantErr                 error
	}{
		{name: "new playlist from the queue", queue: queue, isNew: true, replace: true, want: []playlistCommand{save}},
		{name: "append the queue", queue: queue, want: []playlistCommand{add("a.flac"), add("b.flac"), add("c.flac")}},
		{name: "replace with the queue", queue: queue, replace: true, want: []playlistCommand{rm, save}},
		{name: "replace with the selection", queue: queue, selected: []int{2, 0}, replace: true, selOnly: true,
			want: []playlistCommand{rm, add("c.flac"), add("a.flac")}},
		{name: "new playlist from the selection", queue: queue, selected: []int{1}, isNew: true, replace: true, selOnly: true,
			want: []playlistCommand{add("b.flac")}},
		{name: "selection beyond a shrunk queue", queue: queue[:2], selected: []int{0, 2}, replace: true, selOnly: true,
			wantErr: errQueueChanged},
		{name: "negative selection", queue: queue, selected: []int{-1}, selOnly: true, wantErr: errQueueChanged},
		{name: "selection of an emptied queue", selected: []int{0}, selOnly: true, wantErr: errQueueChanged},
		{name: "append an empty queue", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := queueSavePlan(tt.queue, tt.selected, tt.isNew, tt.replace, tt.selOnly)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("queueSavePlan() error = %v, want %v", err, tt.wantErr)
			}
			// On error, nothing must be planned: not even removing the playlist
			if !slices.Equal(got, tt.want) {
				t.Errorf("queueSavePlan() = %v, want %v", got, tt.want)
			}
		})
	}
}
