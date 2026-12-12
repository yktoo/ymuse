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
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/yktoo/ymuse/internal/config"
	"github.com/yktoo/ymuse/internal/mpd"
)

// sampleElements returns one populated instance of every library path element type
func sampleElements() []LibraryPathElement {
	return []LibraryPathElement{
		NewLevelUpLibElement(),
		NewFilesystemLibElement(),
		&DirLibElement{uri: "Rock/Some Band"},
		&FileLibElement{uri: "Rock/Some Band/01 Intro.flac", title: "01 Intro.flac"},
		NewPlaylistsLibElement(),
		NewPlaylistLibElementName("Favourites"),
		&PlaylistFileLibElement{uri: "Rock/radio.pls", title: "radio.pls"},
		NewGenresLibElement(),
		NewGenreLibElementVal("Jazz"),
		NewArtistsLibElement(),
		NewArtistLibElementVal("Miles Davis"),
		NewAlbumsLibElement(),
		NewAlbumLibElementVal("Kind of Blue"),
		NewTrackLibElementVal("So What"),
	}
}

func TestElementConstructors_CoverAllPrefixes(t *testing.T) {
	for prefix, constructor := range elementConstructors {
		if got := constructor().Prefix(); got != prefix {
			t.Errorf("constructor registered for %q produces an element with prefix %q", prefix, got)
		}
	}
	for _, e := range sampleElements() {
		if _, ok := elementConstructors[e.Prefix()]; !ok {
			t.Errorf("no constructor registered for prefix %q", e.Prefix())
		}
	}
}

func TestLibPathElement_MarshalRoundTrip(t *testing.T) {
	for _, e := range sampleElements() {
		t.Run(e.Prefix(), func(t *testing.T) {
			got, err := UnmarshalLibPathElement(MarshalLibPathElement(e))
			if err != nil {
				t.Fatalf("UnmarshalLibPathElement() error = %v", err)
			}
			if !reflect.DeepEqual(got, e) {
				t.Errorf("round trip = %#v, want %#v", got, e)
			}
		})
	}
}

func TestLibPathElement_MarshalRoundTripEmptyValues(t *testing.T) {
	// Elements with an empty attribute value (an "(unknown)" genre, artist, etc.) must survive a round trip
	for _, e := range []LibraryPathElement{
		NewGenreLibElementVal(""),
		NewArtistLibElementVal(""),
		NewAlbumLibElementVal(""),
		NewTrackLibElementVal(""),
		NewPlaylistLibElementName(""),
		&PlaylistFileLibElement{},
		&DirLibElement{},
		&FileLibElement{},
	} {
		got, err := UnmarshalLibPathElement(MarshalLibPathElement(e))
		if err != nil {
			t.Errorf("%s: UnmarshalLibPathElement() error = %v", e.Prefix(), err)
		} else if !reflect.DeepEqual(got, e) {
			t.Errorf("%s: round trip = %#v, want %#v", e.Prefix(), got, e)
		}
	}
}

func TestUnmarshalLibPathElement_Errors(t *testing.T) {
	tests := []struct {
		name string
		data string
	}{
		{"empty", ""},
		{"missing prefix", "genre"},
		{"unknown prefix", "bogus" + pathFieldSeparator + "x"},
		{"dir with too many fields", "dir" + pathFieldSeparator + "a" + pathFieldSeparator + "b"},
		{"file with one field", "file" + pathFieldSeparator + "a.flac"},
		{"file with three fields", "file" + pathFieldSeparator + "a" + pathFieldSeparator + "b" + pathFieldSeparator + "c"},
		{"playlist with too many fields", "playlist" + pathFieldSeparator + "a" + pathFieldSeparator + "b"},
		{"playlist file with one field", "plfile" + pathFieldSeparator + "a.m3u"},
		{"genre with too many fields", "genre" + pathFieldSeparator + "a" + pathFieldSeparator + "b"},
		{"artist with too many fields", "artist" + pathFieldSeparator + "a" + pathFieldSeparator + "b"},
		{"album with too many fields", "album" + pathFieldSeparator + "a" + pathFieldSeparator + "b"},
		{"track with too many fields", "track" + pathFieldSeparator + "a" + pathFieldSeparator + "b"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := UnmarshalLibPathElement(tt.data); err == nil {
				t.Errorf("UnmarshalLibPathElement(%q) = %#v, want error", tt.data, got)
			}
		})
	}
}

func TestLibPathElement_Properties(t *testing.T) {
	tests := []struct {
		elem     LibraryPathElement
		label    string
		folder   bool
		playable bool
	}{
		{NewLevelUpLibElement(), "", false, false},
		{NewFilesystemLibElement(), "Files", true, true},
		{&DirLibElement{uri: "Rock/Some Band", title: "Some Band"}, "Some Band", true, true},
		{&FileLibElement{uri: "a/b.flac", title: "b.flac"}, "b.flac", false, true},
		{NewPlaylistsLibElement(), "Playlists", true, false},
		{NewPlaylistLibElementName("Mix"), "Mix", false, true},
		{&PlaylistFileLibElement{uri: "a/b.m3u", title: "b.m3u"}, "b.m3u", false, true},
		{NewGenresLibElement(), "Genres", true, false},
		{NewGenreLibElementVal("Jazz"), "Jazz", true, true},
		{NewGenreLibElementVal(""), "(unknown)", true, true},
		{NewArtistsLibElement(), "Artists", true, false},
		{NewArtistLibElementVal("Miles"), "Miles", true, true},
		{NewArtistLibElementVal(""), "(unknown)", true, true},
		{NewAlbumsLibElement(), "Albums", true, false},
		{NewAlbumLibElementVal("Blue"), "Blue", true, true},
		{NewAlbumLibElementVal(""), "(unknown)", true, true},
		{NewTrackLibElementVal("So What"), "So What", false, true},
		{NewTrackLibElementVal(""), "(unknown)", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.elem.Prefix()+"/"+tt.label, func(t *testing.T) {
			if got := tt.elem.Label(); got != tt.label {
				t.Errorf("Label() = %q, want %q", got, tt.label)
			}
			if got := tt.elem.IsFolder(); got != tt.folder {
				t.Errorf("IsFolder() = %v, want %v", got, tt.folder)
			}
			if got := tt.elem.IsPlayable(); got != tt.playable {
				t.Errorf("IsPlayable() = %v, want %v", got, tt.playable)
			}
			if tt.elem.Icon() == "" {
				t.Error("Icon() is empty")
			}
		})
	}
}

func TestLibPathElement_Holders(t *testing.T) {
	// URI holders
	for _, tt := range []struct {
		elem LibraryPathElement
		uri  string
	}{
		{NewFilesystemLibElement(), ""},
		{&DirLibElement{uri: "a/b"}, "a/b"},
		{&FileLibElement{uri: "a/b.flac"}, "a/b.flac"},
	} {
		if got := tt.elem.(URIHolder).URI(); got != tt.uri {
			t.Errorf("%s: URI() = %q, want %q", tt.elem.Prefix(), got, tt.uri)
		}
	}

	// Playlist holders. A playlist file goes by its full URI, and must not be taken for a track or a directory
	var file LibraryPathElement = &PlaylistFileLibElement{uri: "a/b.m3u", title: "b.m3u"}
	if got := file.(PlaylistHolder).PlaylistName(); got != "a/b.m3u" {
		t.Errorf("PlaylistName() = %q, want %q", got, "a/b.m3u")
	}
	if _, ok := file.(URIHolder); ok {
		t.Error("PlaylistFileLibElement must not be a URIHolder")
	}
	if got := NewPlaylistLibElementName("Mix").(PlaylistHolder).PlaylistName(); got != "Mix" {
		t.Errorf("PlaylistName() = %q, want %q", got, "Mix")
	}

	// File details
	if got := (&FileLibElement{length: 125}).Details(); got != "2:05" {
		t.Errorf("Details() = %q, want %q", got, "2:05")
	}
	if got := (&FileLibElement{}).Details(); got != "" {
		t.Errorf("Details() for zero length = %q, want empty", got)
	}
}

func TestLibPathElement_NewChild(t *testing.T) {
	// Every parent must produce a child that holds the attribute it announces
	tests := []struct {
		parent      LibraryPathElement
		wantPrefix  string
		wantAttrID  int
		wantChildID int // ChildAttributeID() of the parent
	}{
		{NewGenresLibElement(), "genre", config.MTAttrGenre, config.MTAttrGenre},
		{NewGenreLibElementVal("Jazz"), "artist", config.MTAttrArtist, config.MTAttrArtist},
		{NewArtistsLibElement(), "artist", config.MTAttrArtist, config.MTAttrArtist},
		{NewArtistLibElementVal("Miles"), "album", config.MTAttrAlbum, config.MTAttrAlbum},
		{NewAlbumsLibElement(), "album", config.MTAttrAlbum, config.MTAttrAlbum},
		{NewAlbumLibElementVal("Blue"), "track", config.MTAttrTrack, config.MTAttrTrack},
	}
	for _, tt := range tests {
		t.Run(tt.parent.Prefix(), func(t *testing.T) {
			parent := tt.parent.(AttributeHolderParent)
			if got := parent.ChildAttributeID(); got != tt.wantChildID {
				t.Errorf("ChildAttributeID() = %d, want %d", got, tt.wantChildID)
			}
			child := parent.NewChild("value")
			if child.Prefix() != tt.wantPrefix {
				t.Errorf("NewChild() prefix = %q, want %q", child.Prefix(), tt.wantPrefix)
			}
			ah := child.(AttributeHolder)
			if ah.AttributeID() != tt.wantAttrID || ah.AttributeValue() != "value" {
				t.Errorf("NewChild() holds (%d, %q), want (%d, %q)", ah.AttributeID(), ah.AttributeValue(), tt.wantAttrID, "value")
			}
		})
	}

	// Playlists produce playlists
	child := NewPlaylistsLibElement().(*PlaylistsLibElement).NewChild("Mix")
	if pl, ok := child.(*PlaylistLibElement); !ok || pl.PlaylistName() != "Mix" {
		t.Errorf("PlaylistsLibElement.NewChild() = %#v, want playlist Mix", child)
	}
}

func TestAttrsToElements(t *testing.T) {
	attrs := []mpd.Attrs{
		{"directory": "Music/Rock"},
		{"file": "Music/Rock/a.flac", "duration": "61.5"},
		{"file": "Music/b.flac", "duration": "bogus"},
		{"playlist": "Music/mix.m3u"},
		{"Last-Modified": "2020-01-01"}, // Neither of the known kinds: skipped
	}
	got := AttrsToElements(attrs, "Music/", nil)
	want := []LibraryPathElement{
		&DirLibElement{uri: "Music/Rock", title: "Rock"},
		&FileLibElement{uri: "Music/Rock/a.flac", title: "Rock/a.flac", length: 61.5},
		&FileLibElement{uri: "Music/b.flac", title: "b.flac"},
		&PlaylistFileLibElement{uri: "Music/mix.m3u", title: "mix.m3u"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("AttrsToElements() = %#v, want %#v", got, want)
	}

	// The root mixes stored playlists with playlist files
	got = AttrsToElements([]mpd.Attrs{{"playlist": "mix.m3u"}, {"playlist": "mix"}}, "/", []string{"mix"})
	want = []LibraryPathElement{
		&PlaylistFileLibElement{uri: "mix.m3u", title: "mix.m3u"},
		&PlaylistLibElement{name: "mix"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("AttrsToElements() of the root = %#v, want %#v", got, want)
	}

	if got := AttrsToElements(nil, "", nil); got == nil || len(got) != 0 {
		t.Errorf("AttrsToElements(nil) = %#v, want an empty slice", got)
	}
}

// newCountingPath returns a new LibraryPath and a pointer to the number of times its change callback fired
func newCountingPath() (*LibraryPath, *int) {
	changes := new(int)
	return NewLibraryPath(func() { *changes++ }), changes
}

func TestLibraryPath_Navigation(t *testing.T) {
	p, changes := newCountingPath()
	if !p.IsRoot() || p.Last() != nil || p.ElementAt(0) != nil {
		t.Fatal("a new path must be the root")
	}

	genres, jazz := NewGenresLibElement(), NewGenreLibElementVal("Jazz")
	p.Append(genres)
	p.Append(jazz)
	if *changes != 2 {
		t.Errorf("changes = %d after two appends, want 2", *changes)
	}
	if p.IsRoot() || p.Last() != jazz || p.ElementAt(0) != genres || p.ElementAt(1) != jazz {
		t.Errorf("unexpected elements %#v", p.Elements())
	}
	if p.ElementAt(-1) != nil || p.ElementAt(2) != nil {
		t.Error("ElementAt() out of range must return nil")
	}

	p.LevelUp()
	if *changes != 3 || p.Last() != genres {
		t.Errorf("after LevelUp(): changes = %d, last = %#v", *changes, p.Last())
	}
	p.LevelUp()
	if *changes != 4 || !p.IsRoot() {
		t.Errorf("after second LevelUp(): changes = %d, root = %v", *changes, p.IsRoot())
	}

	// LevelUp at the root is a no-op and doesn't notify
	p.LevelUp()
	if *changes != 4 || !p.IsRoot() {
		t.Errorf("LevelUp() at root: changes = %d, root = %v", *changes, p.IsRoot())
	}
}

func TestLibraryPath_SetLength(t *testing.T) {
	p, changes := newCountingPath()
	p.SetElements([]LibraryPathElement{NewGenresLibElement(), NewGenreLibElementVal("Jazz"), NewArtistLibElementVal("Miles")})
	if *changes != 1 || len(p.Elements()) != 3 {
		t.Fatalf("SetElements(): changes = %d, len = %d", *changes, len(p.Elements()))
	}

	// Beyond the current length: no-op
	p.SetLength(5)
	if *changes != 1 || len(p.Elements()) != 3 {
		t.Errorf("SetLength(5): changes = %d, len = %d", *changes, len(p.Elements()))
	}

	p.SetLength(1)
	if *changes != 2 || len(p.Elements()) != 1 || p.Last().Prefix() != "genres" {
		t.Errorf("SetLength(1): changes = %d, elements = %#v", *changes, p.Elements())
	}

	p.SetLength(0)
	if *changes != 3 || !p.IsRoot() {
		t.Errorf("SetLength(0): changes = %d, root = %v", *changes, p.IsRoot())
	}
}

func TestLibraryPath_AsFilter(t *testing.T) {
	p, _ := newCountingPath()
	if got := p.AsFilter(); len(got) != 0 {
		t.Errorf("AsFilter() at root = %v, want empty", got)
	}

	p.SetElements([]LibraryPathElement{
		NewGenresLibElement(), // Not an attribute holder: skipped
		NewGenreLibElementVal("Jazz"),
		NewArtistLibElementVal(""),
	})
	got := p.AsFilter(NewAlbumLibElementVal("Blue"))
	want := []string{"Genre", "Jazz", "Artist", "", "Album", "Blue"}
	if !slices.Equal(got, want) {
		t.Errorf("AsFilter() = %q, want %q", got, want)
	}

	// Extra elements must not leak into the path
	if n := len(p.Elements()); n != 3 {
		t.Errorf("path has %d elements after AsFilter(), want 3", n)
	}
	if got := p.AsFilter(); len(got) != 4 {
		t.Errorf("AsFilter() without extras = %q, want 4 items", got)
	}

	// Shortening the path leaves spare capacity in its array: the extras must not be written there, where a slice of
	// the longer path still sees them
	p.SetElements([]LibraryPathElement{NewGenreLibElementVal("Jazz"), NewArtistLibElementVal("Miles"), NewAlbumLibElementVal("Blue")})
	before := p.Elements()
	p.SetLength(1)
	if got, want := p.AsFilter(NewArtistLibElementVal("Coltrane")), []string{"Genre", "Jazz", "Artist", "Coltrane"}; !slices.Equal(got, want) {
		t.Errorf("AsFilter() after SetLength(1) = %q, want %q", got, want)
	}
	if got := before[1].(AttributeHolder).AttributeValue(); got != "Miles" {
		t.Errorf("AsFilter() overwrote the path's array: element 1 = %q, want Miles", got)
	}
}

func TestLibraryPath_MarshalRoundTrip(t *testing.T) {
	paths := [][]LibraryPathElement{
		nil,
		{NewFilesystemLibElement(), &DirLibElement{uri: "Rock"}, &DirLibElement{uri: "Rock/Band"}},
		{NewGenresLibElement(), NewGenreLibElementVal("Jazz"), NewArtistLibElementVal(""), NewAlbumLibElementVal("Blue")},
		{NewPlaylistsLibElement(), NewPlaylistLibElementName("Mix")},
		sampleElements(),
	}
	for _, elements := range paths {
		src, _ := newCountingPath()
		src.SetElements(elements)
		data := src.Marshal()

		dst, changes := newCountingPath()
		if err := dst.Unmarshal(data); err != nil {
			t.Errorf("Unmarshal(%q) error = %v", data, err)
			continue
		}
		if *changes != 1 {
			t.Errorf("Unmarshal() fired %d changes, want 1", *changes)
		}
		if !reflect.DeepEqual(dst.Elements(), elements) {
			t.Errorf("round trip = %#v, want %#v", dst.Elements(), elements)
		}
	}
}

func TestLibraryPath_MarshalFormat(t *testing.T) {
	p, _ := newCountingPath()
	p.SetElements([]LibraryPathElement{NewGenresLibElement(), NewGenreLibElementVal("Jazz")})
	want := "genres" + pathFieldSeparator + pathElementSeparator + "genre" + pathFieldSeparator + "Jazz"
	if got := p.Marshal(); got != want {
		t.Errorf("Marshal() = %q, want %q", got, want)
	}
}

func TestLibraryPath_UnmarshalSkipsEmptyElements(t *testing.T) {
	p, _ := newCountingPath()
	data := pathElementSeparator + "genres" + pathFieldSeparator + pathElementSeparator + pathElementSeparator
	if err := p.Unmarshal(data); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if len(p.Elements()) != 1 || p.Last().Prefix() != "genres" {
		t.Errorf("Unmarshal() elements = %#v, want [genres]", p.Elements())
	}
}

func TestLibraryPath_UnmarshalErrorKeepsPath(t *testing.T) {
	p, changes := newCountingPath()
	orig := []LibraryPathElement{NewGenresLibElement(), NewGenreLibElementVal("Jazz")}
	p.SetElements(orig)

	data := "genres" + pathFieldSeparator + pathElementSeparator + "bogus" + pathFieldSeparator + "x"
	if err := p.Unmarshal(data); err == nil {
		t.Fatal("Unmarshal() with an unknown element succeeded")
	}
	if *changes != 1 {
		t.Errorf("failed Unmarshal() fired a change")
	}
	if !reflect.DeepEqual(p.Elements(), orig) {
		t.Errorf("failed Unmarshal() changed the path to %#v", p.Elements())
	}
}

func TestLibraryPath_UnmarshalLegacyFile(t *testing.T) {
	// Paths saved before the length was added to files have two fields
	e, err := UnmarshalLibPathElement("file" + pathFieldSeparator + "a.flac" + pathFieldSeparator + "A")
	if err != nil {
		t.Fatalf("UnmarshalLibPathElement() error = %v", err)
	}
	if want := (&FileLibElement{uri: "a.flac", title: "A"}); !reflect.DeepEqual(e, want) {
		t.Errorf("UnmarshalLibPathElement() = %#v, want %#v", e, want)
	}
	if _, err := UnmarshalLibPathElement("file" + pathFieldSeparator + "a.flac" + pathFieldSeparator + "A" + pathFieldSeparator + "long"); err == nil {
		t.Error("UnmarshalLibPathElement() with an invalid length succeeded")
	}
}

func FuzzLibraryPathMarshal(f *testing.F) {
	f.Add("Rock/Band", "Song", 125.5)
	f.Add("a"+pathFieldSeparator+"b", "c"+pathElementSeparator+"d", 0.0)
	f.Add(pathEscape+"1", pathEscape, -1.0)
	f.Fuzz(func(t *testing.T, s1, s2 string, length float64) {
		if math.IsNaN(length) {
			t.Skip("NaN never equals itself")
		}
		// Every element made of any values must survive a round trip, alone and in a path
		elements := []LibraryPathElement{
			NewFilesystemLibElement(),
			&DirLibElement{uri: s1},
			&FileLibElement{uri: s1, title: s2, length: length},
			NewPlaylistsLibElement(),
			NewPlaylistLibElementName(s2),
			NewGenresLibElement(),
			NewGenreLibElementVal(s1),
			NewArtistsLibElement(),
			NewArtistLibElementVal(s2),
			NewAlbumsLibElement(),
			NewAlbumLibElementVal(s1),
			NewTrackLibElementVal(s2),
		}
		for _, e := range elements {
			data := MarshalLibPathElement(e)
			got, err := UnmarshalLibPathElement(data)
			if err != nil {
				t.Fatalf("UnmarshalLibPathElement(%q) error = %v", data, err)
			}
			if !reflect.DeepEqual(got, e) {
				t.Fatalf("round trip of %#v = %#v", e, got)
			}
		}
		src, _ := newCountingPath()
		src.SetElements(elements)
		dst, _ := newCountingPath()
		if err := dst.Unmarshal(src.Marshal()); err != nil {
			t.Fatalf("Unmarshal(%q) error = %v", src.Marshal(), err)
		}
		if !reflect.DeepEqual(dst.Elements(), elements) {
			t.Fatalf("path round trip = %#v, want %#v", dst.Elements(), elements)
		}
	})
}

func FuzzLibraryPathUnmarshal(f *testing.F) {
	for _, s := range []string{
		"",
		"genres" + pathFieldSeparator,
		"file" + pathFieldSeparator + "a.flac" + pathFieldSeparator + "a",
		"filesystem" + pathFieldSeparator + pathElementSeparator + "dir" + pathFieldSeparator + "Rock",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, data string) {
		p, _ := newCountingPath()
		if err := p.Unmarshal(data); err != nil {
			return
		}

		// Whatever's accepted must survive a further round trip unchanged
		data2 := p.Marshal()
		p2, _ := newCountingPath()
		if err := p2.Unmarshal(data2); err != nil {
			t.Fatalf("re-Unmarshal(%q) error = %v", data2, err)
		}
		if got := p2.Marshal(); got != data2 {
			t.Fatalf("second round trip = %q, want %q", got, data2)
		}
		if strings.Count(data2, pathElementSeparator) != max(len(p.Elements())-1, 0) {
			t.Fatalf("Marshal() = %q doesn't match %d elements", data2, len(p.Elements()))
		}
	})
}

func TestLibrarySearchFilter(t *testing.T) {
	tests := []struct {
		name, attr, pattern, want string
	}{
		{"plain", "any", "beatles", `(any contains "beatles")`},
		{"empty", "any", "", `(any contains "")`},
		{"double quote", "title", `say "hi"`, `(title contains "say \"hi\"")`},
		{"backslash", "file", `AC\DC`, `(file contains "AC\\DC")`},
		{"trailing backslash", "any", `a\`, `(any contains "a\\")`},
		{"backslash before quote", "any", `\"`, `(any contains "\\\"")`},
		{"single quote", "artist", "Guns N' Roses", `(artist contains "Guns N' Roses")`},
		{"parentheses", "album", "Live (1977)", `(album contains "Live (1977)")`},
		{"unicode", "artist", "Мумий Тролль ♫", `(artist contains "Мумий Тролль ♫")`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := librarySearchFilter(tt.attr, tt.pattern); got != tt.want {
				t.Errorf("librarySearchFilter(%q, %q) = %q, want %q", tt.attr, tt.pattern, got, tt.want)
			}
		})
	}
}
