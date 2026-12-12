// Copyright 2009 The GoMPD Authors. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

import (
	"context"
	"errors"
	"io"
	"net/textproto"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/yktoo/ymuse/internal/mpd/mpdtest"
)

// Tests we want to run
var quoteTests = &[...]*struct {
	source, expected string
}{
	{`test.ogg`, `"test.ogg"`},
	{`test "song".ogg`, `"test \"song\".ogg"`},
	{`test with 'single' and "double" quotes`, `"test with \'single\' and \"double\" quotes"`},
	{`escape \"escaped\"`, `"escape \\\"escaped\\\""`},
	{`just a \`, `"just a \\"`},
	{`04 - ILL - DECAYED LOVE　feat.℃iel.ogg`, `"04 - ILL - DECAYED LOVE　feat.℃iel.ogg"`},
	// Test case provided at https://www.musicpd.org/doc/html/protocol.html#escaping-string-values.
	// NB: we don't support quoting in the "protocol level" mode, hence single quotes get the same treatment as
	// double quotes and there are 3 backslashes before the single quote, too.
	{`(Artist == "foo\'bar\"")`, `"(Artist == \"foo\\\'bar\\\"\")"`},
}

func TestQuote(t *testing.T) {
	t.Parallel()
	// Run tests
	for _, test := range quoteTests {
		if q := quote(test.source); q != test.expected {
			t.Errorf("quote(%s) returned %s; expected %s", test.source, q, test.expected)
		}
	}
}

func BenchmarkQuote(b *testing.B) {
	input := quoteTests[len(quoteTests)-1].source
	for b.Loop() {
		quote(input)
	}
}

func TestQuoteArgs(t *testing.T) {
	t.Parallel()
	quoteArgsTest := []string{`Artist`, `Nightingale`, `Title`, `"Don't Go Away"`}
	expected := `"Artist" "Nightingale" "Title" "\"Don\'t Go Away\""`
	if got := quoteArgs(quoteArgsTest); got != expected {
		t.Errorf("quoteArgs(%v) returned %s; expected %s", quoteArgsTest, got, expected)
	}
}

// testDialer is the dialer used by tests
var testDialer = Dialer{IOTimeout: 5 * time.Second}

// newClient starts a fake MPD server with the given options, of the test's own, and returns a client connected to it,
// along with the server
func newClient(t *testing.T, opts ...mpdtest.Option) (*Client, *mpdtest.Server) {
	t.Helper()
	srv := mpdtest.New(t, opts...)
	return dial(t, srv), srv
}

// dial returns a new client connected to the server
func dial(t *testing.T, srv *mpdtest.Server) *Client {
	t.Helper()
	cli, err := testDialer.Dial(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatalf("Dial(%q) failed: %v", srv.Addr(), err)
	}
	return cli
}

// teardown closes a client or a watcher, failing the test on error. It's safe to call from another goroutine.
func teardown(c io.Closer, t *testing.T) {
	if err := c.Close(); err != nil {
		t.Errorf("Close() failed: %v", err)
	}
}

// libraryFiles returns the URIs of the first n songs in the library, failing the test if there are fewer
func libraryFiles(t *testing.T, cli *Client, n int) []string {
	t.Helper()
	files, err := cli.List("file")
	if err != nil {
		t.Fatalf(`List("file") failed: %v`, err)
	}
	if len(files) < n {
		t.Fatalf("the library has %d songs, want at least %d", len(files), n)
	}
	return files[:n]
}

func attrsEqual(left, right Attrs) bool {
	if len(left) != len(right) {
		return false
	}
	for key, lval := range left {
		if rval, ok := right[key]; !ok || lval != rval {
			return false
		}
	}
	return true
}

func TestPlaylistInfo(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	// Add songs to the current playlist.
	all := 4
	files := libraryFiles(t, cli, all)
	for i := range all {
		if err := cli.Add(files[i]); err != nil {
			t.Fatalf("Add() failed: %v", err)
		}
	}

	pls, err := cli.PlaylistInfo(-1, -1)
	if err != nil {
		t.Fatalf("PlaylistInfo(-1, -1) failed: %v", err)
	}
	if len(pls) != all {
		t.Fatalf("PlaylistInfo(-1, -1) returned %d songs, want %d", len(pls), all)
	}
	for i, song := range pls {
		if _, ok := song["file"]; !ok {
			t.Errorf(`PlaylistInfo: song %d has no "file" attribute`, i)
		}
		pls1, err := cli.PlaylistInfo(i, -1)
		if err != nil {
			t.Fatalf("PlaylistInfo(%d, -1) failed: %v", i, err)
		}
		if !attrsEqual(pls[i], pls1[0]) {
			t.Errorf("song at position %d is %v; want %v", i, pls[i], pls1[0])
		}
	}

	pls, err = cli.PlaylistInfo(2, 4)
	if err != nil {
		t.Fatalf("PlaylistInfo(2, 4) failed: %v", err)
	}
	if len(pls) != 2 {
		t.Fatalf("PlaylistInfo(2, 4) returned %d songs, want 2", len(pls))
	}
}

func TestListInfo(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t, mpdtest.Library(
		mpdtest.Song{File: "z.ogg", Duration: 5, Tags: []mpdtest.Tag{{Name: "Title", Value: "Zed"}}},
		mpdtest.Song{File: "a/y.ogg"},
		mpdtest.Song{File: "a/b/x.ogg"},
		mpdtest.Song{File: "a/b/w.ogg"},
	))
	defer teardown(cli, t)
	if err := cli.PlaylistSave("Mix"); err != nil {
		t.Fatalf("PlaylistSave() failed: %v", err)
	}

	// summary lists the entries' kind and name, with the file's lowercased title and duration
	summary := func(uri string) []string {
		t.Helper()
		ls, err := cli.ListInfo(uri)
		if err != nil {
			t.Fatalf("ListInfo(%q) failed: %v", uri, err)
		}
		var s []string
		for _, item := range ls {
			switch {
			case item["file"] != "":
				s = append(s, "file "+item["file"]+" "+item["title"]+" "+item["duration"])
			case item["directory"] != "":
				s = append(s, "directory "+item["directory"])
			case item["playlist"] != "":
				s = append(s, "playlist "+item["playlist"])
			default:
				t.Errorf("ListInfo(%q): an entry is neither a file, a directory nor a playlist: %v", uri, item)
			}
		}
		return s
	}
	for _, tt := range []struct {
		uri  string
		want []string
	}{
		// Songs, then directories, then, at the root only, the stored playlists
		{"", []string{"file z.ogg Zed 5.000", "directory a", "playlist Mix"}},
		{"a", []string{"file a/y.ogg  ", "directory a/b"}},
		{"a/b/", []string{"file a/b/w.ogg  ", "file a/b/x.ogg  "}},
		// A song lists itself
		{"z.ogg", []string{"file z.ogg Zed 5.000"}},
	} {
		if got := summary(tt.uri); !slices.Equal(got, tt.want) {
			t.Errorf("ListInfo(%q) = %q, want %q", tt.uri, got, tt.want)
		}
	}

	var mpdErr Error
	if _, err := cli.ListInfo("b"); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorNoExist {
		t.Errorf(`ListInfo("b") error = %v, want ErrorNoExist`, err)
	}
}

func TestCurrentSong(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	attrs, err := cli.CurrentSong()
	if err != nil {
		t.Fatalf("CurrentSong() failed: %v", err)
	}
	if len(attrs) == 0 {
		return // no current song
	}
	if _, ok := attrs["file"]; !ok {
		t.Fatalf("current song (attrs=%v) has no file attribute", attrs)
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	// The fake greets as the MPD version the contract tests were checked against
	if got := cli.Version(); got != "0.24.0" {
		t.Errorf("Version() = %q, want 0.24.0", got)
	}
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	id, err := cli.Update("foo")
	if err != nil {
		t.Fatalf("Update() failed: %v", err)
	}
	if id < 1 {
		t.Errorf("job id is too small: %d", id)
	}
}

func TestRescan(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	id, err := cli.Rescan("foo")
	if err != nil {
		t.Fatalf("Rescan() failed: %v", err)
	}
	if id < 1 {
		t.Errorf("job id is too small: %d", id)
	}
}

func TestListOutputs(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	outputs, err := cli.ListOutputs()
	if err != nil {
		t.Fatalf(`ListOutputs() failed: %v`, err)
	}
	expected := []Attrs{{
		"outputid":      "0",
		"outputname":    "downstairs",
		"outputenabled": "1",
	}, {
		"outputid":      "1",
		"outputname":    "upstairs",
		"outputenabled": "0",
	}}
	if len(outputs) != 2 {
		t.Errorf(`Listed %d outputs, expected %d`, len(outputs), 2)
	}
	for i, o := range outputs {
		if len(o) != 3 {
			t.Errorf(`Output should contain 3 keys, got %d`, len(o))
		}
		for k, v := range expected[i] {
			if outputs[i][k] != v {
				t.Errorf(`Expected property %s for key "%s", got %s`, v, k, outputs[i][k])
			}
		}
	}
}

func TestEnableOutput(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	if err := cli.EnableOutput(1); err != nil {
		t.Fatalf("EnableOutput() failed: %v", err)
	}
}

func TestDisableOutput(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	if err := cli.DisableOutput(1); err != nil {
		t.Fatalf("DisableOutput() failed: %v", err)
	}
}

func TestPlaylistFunctions(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	files := libraryFiles(t, cli, 2)
	var err error
	for i := range 2 {
		if err = cli.PlaylistAdd("Test Playlist", files[i]); err != nil {
			t.Fatalf("PlaylistAdd() failed: %v", err)
		}
	}
	attrs, err := cli.ListPlaylists()
	if err != nil {
		t.Fatalf("ListPlaylists() failed: %v", err)
	}
	if i := attrsListIndex(attrs, "playlist", "Test Playlist"); i < 0 {
		t.Fatalf("Couldn't find playlist \"Test Playlist\" in %v\n", attrs)
	}
	playlist, err := cli.PlaylistContents("Test Playlist")
	if err != nil {
		t.Fatalf("PlaylistContents() failed: %v", err)
	}
	if len(playlist) != 2 || playlist[0]["file"] != files[0] || playlist[1]["file"] != files[1] {
		t.Fatalf("PlaylistContents returned %v; want %q and %q", playlist, files[0], files[1])
	}
	// Remove the rename target, if any; it may well not exist
	_ = cli.PlaylistRemove("Test Playlist 2")
	if err = cli.PlaylistRename("Test Playlist", "Test Playlist 2"); err != nil {
		t.Fatalf("PlaylistRename() failed: %v", err)
	}
	if err = cli.Clear(); err != nil {
		t.Fatalf("Clear() failed: %v", err)
	}
	if err = cli.PlaylistLoad("Test Playlist 2", -1, -1); err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	attrs, err = cli.PlaylistInfo(-1, -1)
	if err != nil {
		t.Fatalf("PlaylistInfo() failed: %v", err)
	}
	if !attrsListEqualKey(playlist, attrs, "file") {
		t.Fatalf("Unexpected playlist: %v != %v\n", attrs, playlist)
	}
	if err = cli.PlaylistRemove("Test Playlist 2"); err != nil {
		t.Fatalf("PlaylistRemove() failed: %v", err)
	}
	attrs, err = cli.ListPlaylists()
	if err != nil {
		t.Fatalf("ListPlaylists() failed: %v", err)
	}
	if i := attrsListIndex(attrs, "playlist", "Test Playlist 2"); i > -1 {
		t.Fatalf("Found playlist \"Test Playlist 2\" in %v\n", attrs)
	}
	if err = cli.PlaylistSave("Test Playlist"); err != nil {
		t.Fatalf("PlaylistSave() failed: %v", err)
	}
	attrs, err = cli.PlaylistContents("Test Playlist")
	if err != nil {
		t.Fatalf("PlaylistContents() failed: %v", err)
	}
	if !attrsListEqual(playlist, attrs) {
		t.Fatalf("Unexpected playlist: %v != %v\n", attrs, playlist)
	}
}

func attrsListIndex(attrs []Attrs, key, value string) int {
	for i, attr := range attrs {
		if attr[key] == value {
			return i
		}
	}
	return -1
}

func attrsListEqual(a, b []Attrs) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !attrsEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

func attrsListEqualKey(a, b []Attrs, key string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i][key] != b[i][key] {
			return false
		}
	}
	return true
}

func TestResponseErrorHandling(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	for name, fn := range map[string]func() error{
		// “list” requires an argument
		"in readList":      func() error { _, err := cli.Command("list").Strings("file"); return err },
		"in readAttrsList": func() error { _, err := cli.PlaylistContents("does_not_exist"); return err },
		"in readAttrs":     func() error { _, err := cli.Update(""); return err },
		"in readOKLine":    func() error { return cli.Delete(123, -1) },
		"in ListInfo":      func() error { _, err := cli.ListInfo("does_not_exist"); return err },
		"in List":          func() error { _, err := cli.List(""); return err },
	} {
		t.Run(name, func(t *testing.T) {
			if err := fn(); err == nil {
				t.Errorf("did not fail on MPD error response")
			} else if _, ok := err.(Error); !ok {
				t.Errorf("did not fail with an mpd.Error")
			}
		})
	}
}

func TestAlbumArt(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)
	tests := []struct {
		name    string
		uri     string
		want    []byte
		wantErr bool
	}{
		{"artwork as a whole", "/file/with/small-artwork", []byte{0x01, 0x02, 0x03, 0x04, 0x05}, false},
		{"artwork in chunks", "/file/with/huge-artwork", []byte{0x01, 0x02, 0x03, 0x04, 0x05}, false},
		{"nonexistent artwork", "some_wrong_file", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := cli.AlbumArt(tt.uri)
			if (err != nil) != tt.wantErr {
				t.Errorf("AlbumArt() error = %v, wantErr %v", err, tt.wantErr)
			} else if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("AlbumArt() got = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestReadPicture(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)
	tests := []struct {
		name    string
		uri     string
		want    []byte
		wantErr bool
	}{
		{"artwork as a whole", "/file/with/small-artwork", []byte{0x01, 0x02, 0x03, 0x04, 0x05}, false},
		{"artwork in chunks", "/file/with/huge-artwork", []byte{0x01, 0x02, 0x03, 0x04, 0x05}, false},
		{"nonexistent artwork", "some_wrong_file", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := cli.ReadPicture(tt.uri)
			if (err != nil) != tt.wantErr {
				t.Errorf("ReadPicture() error = %v, wantErr %v", err, tt.wantErr)
			} else if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("ReadPicture() got = %v, want %v", got, tt.want)
			}
		})
	}
	// Failed requests must leave the connection in sync
	if _, err := cli.Status(); err != nil {
		t.Errorf("Status() after ReadPicture() calls failed: %v", err)
	}
}

func TestClient_ReadPictureWithoutPicture(t *testing.T) {
	t.Parallel()
	c, _ := newClient(t)
	defer teardown(c, t)

	// MPD responds with a bare OK: that's no picture, and not a reason to drop the connection
	data, err := c.ReadPicture("/file/without-picture")
	if err != nil || len(data) != 0 {
		t.Errorf("ReadPicture() = %v, %v, want empty data and no error", data, err)
	}
	if c.Err() != nil {
		t.Fatalf("Err() after ReadPicture() = %v, want nil", c.Err())
	}
	if _, err := c.Status(); err != nil {
		t.Errorf("Status() after ReadPicture() failed: %v", err)
	}
}

func TestClient_ReadPictureMalformedLength(t *testing.T) {
	t.Parallel()
	for _, uri := range []string{"/file/with/negative-length", "/file/with/huge-length", "/file/with/negative-size"} {
		t.Run(uri, func(t *testing.T) {
			c, _ := newClient(t)
			defer teardown(c, t)

			// The response can't be trusted: it must fail the connection instead of panicking or allocating the
			// announced amount of memory
			data, err := c.ReadPicture(uri)
			var protoErr textproto.ProtocolError
			if !errors.As(err, &protoErr) || data != nil {
				t.Errorf("ReadPicture() = %v, %v, want no data and a protocol error", data, err)
			}
			if c.Err() == nil {
				t.Error("Err() after ReadPicture() = nil, want the connection failed")
			}
		})
	}
}

func TestErrorResponses(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	// MPD reports the index of the failed command in a command list
	cl := cli.BeginCommandList()
	cl.Clear()
	if err := cl.Delete(12345, -1); err != nil {
		t.Fatalf("CommandList.Delete() = %v", err)
	}
	var mpdErr Error
	if err := cl.End(); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorArg || mpdErr.CommandListIndex != 1 {
		t.Errorf("CommandList.End() = %#v, want ErrorArg at index 1", err)
	}

	// An empty command is an error too
	if err := cli.Command("").OK(); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorUnknown {
		t.Errorf(`Command("") = %#v, want ErrorUnknown`, err)
	}
	if _, err := cli.Status(); err != nil {
		t.Errorf("Status() after the errors failed: %v", err)
	}
}

func TestRangeArg(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		start, end int
		want       string
		wantErr    bool
	}{
		{0, -1, "0", false},
		{3, -1, "3", false},
		{0, 2, "0:2", false},
		{3, 5, "3:5", false},
		{5, 3, "5:3", false}, // Checked by MPD
		{-1, -1, "", true},
		{-1, 3, "", true},
	} {
		got, err := rangeArg(tc.start, tc.end)
		if got != tc.want || (err != nil) != tc.wantErr {
			t.Errorf("rangeArg(%d, %d) = %q, %v, want %q, error %v", tc.start, tc.end, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestRangeFunctions_NegativeStart(t *testing.T) {
	t.Parallel()
	// A negative start with a non-negative end is an error everywhere, and so are both negative, except where that
	// means the whole queue. Errors are returned before anything is sent
	cli, _ := newClient(t)
	defer teardown(cli, t)
	cl := cli.BeginCommandList()
	for _, r := range []struct{ start, end int }{{-1, 3}, {-1, -1}} {
		wholeQueue := r.end < 0
		check := func(name string, err error, wantErr bool) {
			t.Helper()
			if wantErr && !errors.Is(err, errNegativeStart) || !wantErr && err != nil {
				t.Errorf("%s(%d, %d) error = %v, want error %v", name, r.start, r.end, err, wantErr)
			}
		}
		_, err := cli.PlaylistInfo(r.start, r.end)
		check("Client.PlaylistInfo", err, !wholeQueue)
		check("Client.Shuffle", cli.Shuffle(r.start, r.end), !wholeQueue)
		check("Client.Delete", cli.Delete(r.start, r.end), true)
		check("Client.Move", cli.Move(r.start, r.end, 0), true)
		check("CommandList.Shuffle", cl.Shuffle(r.start, r.end), !wholeQueue)
		check("CommandList.Delete", cl.Delete(r.start, r.end), true)
		check("CommandList.Move", cl.Move(r.start, r.end, 0), true)
	}
	// Only the whole-queue shuffle was queued
	if n := cl.cmdQ.Len(); n != 1 {
		t.Errorf("command list has %d commands, want 1", n)
	}
	if err := cl.End(); err != nil {
		t.Errorf("CommandList.End() = %v", err)
	}
}

func TestShuffle(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)
	files := func() []string {
		t.Helper()
		attrs, err := cli.PlaylistInfo(-1, -1)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, a := range attrs {
			names = append(names, a["file"])
		}
		return names
	}
	for _, f := range libraryFiles(t, cli, 3) {
		if err := cli.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	before := files()

	// The fake server reverses instead of shuffling, so the result is predictable. A single position is left alone
	if err := cli.Shuffle(0, 2); err != nil {
		t.Fatal(err)
	}
	if err := cli.Shuffle(2, -1); err != nil {
		t.Fatal(err)
	}
	after := files()
	if after[0] != before[1] || after[1] != before[0] || after[2] != before[2] {
		t.Errorf("queue after Shuffle(0, 2) and Shuffle(2, -1) starts with %v, was %v", after[:3], before[:3])
	}

	// A range beyond the queue is refused by MPD
	var mpdErr Error
	if err := cli.Shuffle(0, len(before)+1); !errors.As(err, &mpdErr) {
		t.Errorf("Shuffle beyond the queue = %v, want an MPD error", err)
	}
}

func TestFind(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	attrs, err := cli.Find("genre", "Rock", "artist", "")
	if err != nil {
		t.Fatalf("Find() failed: %v", err)
	}
	if len(attrs) != 0 { // Songs without an artist are all odd, hence Jazz
		t.Errorf("Find(Rock, no artist) = %v, want none", attrs)
	}

	attrs, err = cli.Find("artist", "Artist 4", "genre", "Rock")
	if err != nil {
		t.Fatalf("Find() failed: %v", err)
	}
	var files []string
	for _, a := range attrs {
		if a["Artist"] != "Artist 4" || a["Genre"] != "Rock" {
			t.Errorf("Find() returned non-matching %v", a)
		}
		files = append(files, a["file"])
	}
	if want := songs(4, 14, 24, 34, 44, 54, 64, 74, 84, 94); !slices.Equal(files, want) {
		t.Errorf("Find() files = %v, want %v", files, want)
	}

	if _, err := cli.Find("artist"); err == nil {
		t.Error("Find() with an incomplete filter succeeded")
	}
}

func TestAttrs_add(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		values []string
		want   string
	}{
		{"single", []string{"1"}, "1"},
		{"distinct", []string{"One", "Two"}, "One; Two"},
		{"duplicate", []string{"1", "1"}, "1"},
		{"duplicate among others", []string{"One", "Two", "One", "Three", "Two"}, "One; Two; Three"},
		{"part of another value", []string{"10", "1", "0"}, "10; 1; 0"},
		{"different case", []string{"Rock", "rock"}, "Rock; rock"},
		{"duplicate with a separator", []string{"a; b", "a; b"}, "a; b"},
		{"empty", []string{"", ""}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := Attrs{}
			for _, v := range tt.values {
				a.add("Key", v)
			}
			if got := a["Key"]; got != tt.want {
				t.Errorf("adding %q gives %q, want %q", tt.values, got, tt.want)
			}
		})
	}
}

func TestAttrs_RepeatedKeys(t *testing.T) {
	t.Parallel()
	// A tag MPD sends several times keeps all its values, in order, whichever way the response is read
	cli, _ := newClient(t, mpdtest.Library(
		mpdtest.Song{File: "duet.flac", Tags: []mpdtest.Tag{
			{Name: "Artist", Value: "One"}, {Name: "Title", Value: "Duet"}, {Name: "Artist", Value: "Two"}, {Name: "Artist", Value: "Three"},
		}},
		mpdtest.Song{File: "solo.flac", Tags: []mpdtest.Tag{{Name: "Artist", Value: "Solo"}}},
	))
	defer teardown(cli, t)
	const want = "One; Two; Three"
	check := func(what string, attrs Attrs, key string) {
		t.Helper()
		if got := attrs[key]; got != want {
			t.Errorf("%s: %s = %q, want %q", what, key, got, want)
		}
	}

	// A list of entries
	songs, err := cli.Find("file", "duet.flac")
	if err != nil || len(songs) != 1 {
		t.Fatalf("Find() = %v, %v, want one song", songs, err)
	}
	check("Find()", songs[0], "Artist")
	if songs[0]["Title"] != "Duet" {
		t.Errorf("Find(): Title = %q, want Duet", songs[0]["Title"])
	}

	// ListInfo is checked against a real MPD only, by the contract tests: the fake's lsinfo doesn't serve the library

	// A single set of attributes, also in a command list
	if err := cli.Add("duet.flac"); err != nil {
		t.Fatalf("Add() failed: %v", err)
	}
	if err := cli.Play(0); err != nil {
		t.Fatalf("Play() failed: %v", err)
	}
	song, err := cli.CurrentSong()
	if err != nil {
		t.Fatalf("CurrentSong() failed: %v", err)
	}
	check("CurrentSong()", song, "Artist")
	cmdl := cli.BeginCommandList()
	promised := cmdl.CurrentSong()
	if err := cmdl.End(); err != nil {
		t.Fatalf("command list failed: %v", err)
	}
	song, err = promised.Value()
	if err != nil {
		t.Fatalf("CurrentSong() in a command list failed: %v", err)
	}
	check("CurrentSong() in a command list", song, "Artist")
}
