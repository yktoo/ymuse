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
	"sync"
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
	quoteArgsTest := []string{`Artist`, `Nightingale`, `Title`, `"Don't Go Away"`}
	expected := `"Artist" "Nightingale" "Title" "\"Don\'t Go Away\""`
	if got := quoteArgs(quoteArgsTest); got != expected {
		t.Errorf("quoteArgs(%v) returned %s; expected %s", quoteArgsTest, got, expected)
	}
}

// testServers holds the fake MPD server of each running test
var testServers sync.Map // *testing.T -> *mpdtest.Server

// testServer returns the fake MPD server of the test, starting it if needed. Each test gets its own server, so that
// tests don't depend on each other's state
func testServer(t *testing.T) *mpdtest.Server {
	t.Helper()
	if s, ok := testServers.Load(t); ok {
		return s.(*mpdtest.Server)
	}
	s := mpdtest.New(t)
	testServers.Store(t, s)
	t.Cleanup(func() { testServers.Delete(t) })
	return s
}

// testDialer is the dialer used by tests
var testDialer = Dialer{Timeout: 5 * time.Second}

func localDial(t *testing.T) *Client {
	t.Helper()
	srv := testServer(t)
	cli, err := testDialer.Dial(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatalf("Dial(%q) = %v, %s want PTR, nil", srv.Addr(), cli, err)
	}
	return cli
}

// teardown closes a client or a watcher, failing the test on error. It's safe to call from another goroutine.
func teardown(c io.Closer, t *testing.T) {
	if err := c.Close(); err != nil {
		t.Errorf("Close() = %s need nil", err)
	}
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
	cli := localDial(t)
	defer teardown(cli, t)

	// Add songs to the current playlist.
	all := 4
	files, err := cli.GetFiles()
	if err != nil {
		t.Fatalf("Client.GetFiles failed: %s\n", err)
	}
	if len(files) < all {
		t.Fatalf("Add more then %d audio file to your MPD to run this test.", all)
	}
	for i := range all {
		if err = cli.Add(files[i]); err != nil {
			t.Fatalf("Client.Add failed: %s\n", err)
		}
	}

	pls, err := cli.PlaylistInfo(-1, -1)
	if err != nil {
		t.Fatalf("Client.PlaylistInfo(-1, -1) = %v, %s need _, nil", pls, err)
	}
	if len(pls) != all {
		t.Fatalf("Client.PlaylistInfo(-1, -1) len = %d need %d", len(pls), all)
	}
	for i, song := range pls {
		if _, ok := song["file"]; !ok {
			t.Errorf(`PlaylistInfo: song %d has no "file" attribute`, i)
		}
		pls1, err := cli.PlaylistInfo(i, -1)
		if err != nil {
			t.Errorf("Client.PlaylistInfo(%d, -1) = %v, %s need _, nil", i, pls1, err)
		}
		if !attrsEqual(pls[i], pls1[0]) {
			t.Errorf("song at position %d is %v; want %v", i, pls[i], pls1[0])
		}
	}

	pls, err = cli.PlaylistInfo(2, 4)
	if err != nil {
		t.Fatalf("Client.PlaylistInfo(2, 4) = %v, %s need _, nil", pls, err)
	}
	if len(pls) != 2 {
		t.Fatalf("Client.PlaylistInfo(2, 4) len = %d need 2", len(pls))
	}
}

func TestListInfo(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	fileCount, dirCount, plsCount := 0, 0, 0

	ls, err := cli.ListInfo("foo")
	if err != nil {
		t.Fatalf(`Client.ListInfo("") = %v, %s need _, nil`, ls, err)
	}
	for i, item := range ls {
		if _, ok := item["file"]; ok {
			fileCount++
			for _, field := range []string{"last-modified", "artist", "title", "track"} {
				if _, ok := item[field]; !ok {
					t.Errorf(`ListInfo: file item %d has no "%s" field`, i, field)
				}
			}
		} else if _, ok := item["directory"]; ok {
			dirCount++
		} else if _, ok := item["playlist"]; ok {
			plsCount++
		} else {
			t.Errorf("ListInfo: item %d has no file/directory/playlist attribute", i)
		}
	}

	if expected := 100; fileCount != expected {
		t.Errorf(`ListInfo: expected %d files, got %d`, expected, fileCount)
	}
	if expected := 2; dirCount != expected {
		t.Errorf(`ListInfo: expected %d directories, got %d`, expected, dirCount)
	}
	if expected := 1; plsCount != expected {
		t.Errorf(`ListInfo: expected %d playlists, got %d`, expected, plsCount)
	}
}

func TestListAllInfo(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	ls, err := cli.ListAllInfo("/")
	if err != nil {
		t.Fatalf(`ListAllInfo("/") error = %v, want nil`, err)
	}
	// Only songs are returned, without the directory
	if len(ls) != 100 {
		t.Fatalf(`ListAllInfo("/") returned %d entries, want 100`, len(ls))
	}
	for i, item := range ls {
		if item["file"] == "" || item["Title"] == "" || item["Last-Modified"] == "" {
			t.Errorf("ListAllInfo: entry %d = %v, want file, Title and Last-Modified", i, item)
		}
	}

	// The response must have been consumed entirely, leaving the connection in sync
	if status, err := cli.Status(); err != nil || status["state"] == "" {
		t.Errorf("Status() after ListAllInfo() = %v, %v, want a status", status, err)
	}
}

func TestSticker(t *testing.T) {
	testCases := []struct {
		Song, Name, Value string
	}{
		{"song0000.ogg", "rating", "superb"},
		{"song0000.ogg", "num_rating", "10"},
	}

	cli := localDial(t)
	defer teardown(cli, t)

	t.Run("Set", func(t *testing.T) {
		for _, tc := range testCases {
			if err := cli.StickerSet(tc.Song, tc.Name, tc.Value); err != nil {
				t.Fatalf("Client.StickerSet of %v failed: %v", tc, err)
			}
		}
	})
	t.Run("Get", func(t *testing.T) {
		for _, tc := range testCases {
			s, err := cli.StickerGet(tc.Song, tc.Name)
			if err != nil {
				t.Fatalf("Client.StickerGet of %v failed: %v", tc, err)
			}
			if s.Value != tc.Value {
				t.Errorf("Client.StickerGet of %v is %v; want %v", tc, s.Value, tc.Value)
			}
		}
	})
	t.Run("List", func(t *testing.T) {
		stks, err := cli.StickerList(testCases[0].Song)
		if err != nil {
			t.Fatalf("Client.StickerList failed: %v", err)
		}
		if len(stks) != len(testCases) {
			t.Errorf("Client.StickerList returned %v stickers; want %v", len(stks), len(testCases))
		}
	})
	t.Run("Find", func(t *testing.T) {
		for _, tc := range testCases {
			files, stks, err := cli.StickerFind("", tc.Name)
			if err != nil {
				t.Fatalf("Client.StickerFind(%q) failed: %v", tc.Name, err)
			}
			if len(files) != len(stks) {
				t.Errorf("Client.StickerFind(%q) returned %v files and %v stickers", tc.Name, len(files), len(stks))
			}
			if len(files) != 1 {
				t.Errorf("Client.StickerFind(%q) returned %v file; need 1", tc.Name, len(files))
			}
		}
	})
	t.Run("Delete", func(t *testing.T) {
		for i, tc := range testCases {
			if err := cli.StickerDelete(tc.Song, tc.Name); err != nil {
				t.Fatalf("Client.StickerDelete of %v failed: %v", tc, err)
			}
			stks, err := cli.StickerList(testCases[0].Song)
			if err != nil {
				t.Fatalf("Client.StickerList failed: %v", err)
			}
			if len(stks) != len(testCases)-i-1 {
				t.Fatalf("Client.StickerList returned %v stickers; want %v", len(stks), len(testCases)-i-1)
			}
		}
	})
}

func TestCurrentSong(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	attrs, err := cli.CurrentSong()
	if err != nil {
		t.Fatalf("Client.CurrentSong() = %v, %s need _, nil", attrs, err)
	}
	if len(attrs) == 0 {
		return // no current song
	}
	if _, ok := attrs["file"]; !ok {
		t.Fatalf("current song (attrs=%v) has no file attribute", attrs)
	}
}

func TestReadComments(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	attrs, err := cli.ReadComments("foo.mp3")
	if err != nil {
		t.Fatalf(`Client.ReadComments("foo.mp3") = %v, %s need _, nil`, attrs, err)
	}
	if _, ok := attrs["TITLE"]; !ok {
		t.Fatalf("comments (attrs=%v) has no ARTIST attribute", attrs)
	}
}

func TestVersion(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	if cli.Version() != "0.23.0" {
		t.Errorf("Client.Version failed: %s != gompd0.1", cli.Version())
	}
}

func TestPing(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	if err := cli.Ping(); err != nil {
		t.Errorf("Client.Ping failed: %s", err)
	}
}

func TestUpdate(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	id, err := cli.Update("foo")
	if err != nil {
		t.Fatalf("Client.Update failed: %s\n", err)
	}
	if id < 1 {
		t.Errorf("job id is too small: %d", id)
	}
}

func TestRescan(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	id, err := cli.Rescan("foo")
	if err != nil {
		t.Fatalf("Client.Rescan failed: %s\n", err)
	}
	if id < 1 {
		t.Errorf("job id is too small: %d", id)
	}
}

func TestListOutputs(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	outputs, err := cli.ListOutputs()
	if err != nil {
		t.Fatalf(`Client.ListOutputs() = %v, %s need _, nil`, outputs, err)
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
	cli := localDial(t)
	defer teardown(cli, t)

	if err := cli.EnableOutput(1); err != nil {
		t.Fatalf("Client.EnableOutput failed: %s\n", err)
	}
}

func TestDisableOutput(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	if err := cli.DisableOutput(1); err != nil {
		t.Fatalf("Client.DisableOutput failed: %s\n", err)
	}
}

func TestPlaylistFunctions(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	files, err := cli.GetFiles()
	if err != nil {
		t.Fatalf("Client.GetFiles failed: %s\n", err)
	}
	if len(files) < 2 {
		t.Log("Add more then 1 audio file to your MPD to run this test.")
		return
	}
	for i := range 2 {
		if err = cli.PlaylistAdd("Test Playlist", files[i]); err != nil {
			t.Fatalf("Client.PlaylistAdd failed: %s\n", err)
		}
	}
	attrs, err := cli.ListPlaylists()
	if err != nil {
		t.Fatalf("Client.ListPlaylists failed: %s\n", err)
	}
	if i := attrsListIndex(attrs, "playlist", "Test Playlist"); i < 0 {
		t.Fatalf("Couldn't find playlist \"Test Playlist\" in %v\n", attrs)
	}
	attrs, err = cli.PlaylistContents("Test Playlist")
	if err != nil {
		t.Fatalf("Client.PlaylistContents failed: %s\n", err)
	}
	if i := attrsListIndex(attrs, "file", files[0]); i < 0 {
		t.Fatalf("Couldn't find song %q in %v", files[0], attrs)
	}
	if err = cli.PlaylistDelete("Test Playlist", 0); err != nil {
		t.Fatalf("Client.PlaylistDelete failed: %s\n", err)
	}
	playlist, err := cli.PlaylistContents("Test Playlist")
	if err != nil {
		t.Fatalf("Client.PlaylistContents failed: %s\n", err)
	}
	if !attrsListEqual(playlist, attrs[1:]) {
		t.Fatalf("PlaylistContents returned %v; want %v", playlist, attrs[1:])
	}
	// Remove the rename target, if any; it may well not exist
	_ = cli.PlaylistRemove("Test Playlist 2")
	if err = cli.PlaylistRename("Test Playlist", "Test Playlist 2"); err != nil {
		t.Fatalf("Client.PlaylistRename failed: %s\n", err)
	}
	if err = cli.Clear(); err != nil {
		t.Fatalf("Client.Clear failed: %s\n", err)
	}
	if err = cli.PlaylistLoad("Test Playlist 2", -1, -1); err != nil {
		t.Fatalf("Client.Load failed: %s\n", err)
	}
	attrs, err = cli.PlaylistInfo(-1, -1)
	if err != nil {
		t.Fatalf("Client.PlaylistInfo failed: %s\n", err)
	}
	if !attrsListEqualKey(playlist, attrs, "file") {
		t.Fatalf("Unexpected playlist: %v != %v\n", attrs, playlist)
	}
	if err = cli.PlaylistClear("Test Playlist 2"); err != nil {
		t.Fatalf("Client.PlaylistClear failed: %s\n", err)
	}
	attrs, err = cli.PlaylistContents("Test Playlist 2")
	if err != nil {
		t.Fatalf("Client.PlaylistContents failed: %s\n", err)
	}
	if len(attrs) != 0 {
		t.Fatalf("Unexpected number of songs: %d != 0\n", len(attrs))
	}
	if err = cli.PlaylistRemove("Test Playlist 2"); err != nil {
		t.Fatalf("Client.PlaylistRemove failed: %s\n", err)
	}
	attrs, err = cli.ListPlaylists()
	if err != nil {
		t.Fatalf("Client.ListPlaylists failed: %s\n", err)
	}
	if i := attrsListIndex(attrs, "playlist", "Test Playlist 2"); i > -1 {
		t.Fatalf("Found playlist \"Test Playlist 2\" in %v\n", attrs)
	}
	if err = cli.PlaylistSave("Test Playlist"); err != nil {
		t.Fatalf("Client.PlaylistSave failed: %s\n", err)
	}
	attrs, err = cli.PlaylistContents("Test Playlist")
	if err != nil {
		t.Fatalf("Client.PlaylistContents failed: %s\n", err)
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

func TestPriority(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)
	for _, tc := range []struct {
		priority, start, end int
		ok                   bool
	}{
		{255, 1, 1, true},
		{255, 1, 1, true},
		{256, 1, -1, false},
		{-1, 1, 1, false},
	} {
		// if tc.ok is true,, err should be nil
		err := cli.SetPriority(tc.priority, tc.start, tc.end)
		if err != nil && tc.ok {
			t.Errorf("Client.SetPriority failed: %s", err)
		}
		if err == nil && !tc.ok {
			t.Errorf("Client.SetPriority succeeded when it should fail")
		}
	}
}

func TestPriorityID(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)
	for _, tc := range []struct {
		priority, id int
		ok           bool
	}{
		{255, 1, true},
		{255, 1, true},
		{256, 1, false},
		{-1, 1, false},
		{1, -1, false},
	} {
		// if tc.ok is true,, err should be nil
		err := cli.SetPriorityID(tc.priority, tc.id)
		if err != nil && tc.ok {
			t.Errorf("Client.SetPriorityID failed: %s", err)
		}
		if err == nil && !tc.ok {
			t.Errorf("Client.SetPriorityID succeeded when it should fail")
		}
	}
}

func TestAddIDAtPosition(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	for _, uri := range []string{"song0001.ogg", "song0002.ogg"} {
		if _, err := cli.AddID(uri, -1); err != nil {
			t.Fatalf("Client.AddID(%q, -1) failed: %s", uri, err)
		}
	}
	// Insert in the middle and at the beginning
	if _, err := cli.AddID("song0003.ogg", 1); err != nil {
		t.Fatalf("Client.AddID(1) failed: %s", err)
	}
	if _, err := cli.AddID("song0004.ogg", 0); err != nil {
		t.Fatalf("Client.AddID(0) failed: %s", err)
	}
	// Position equal to the queue length appends
	if _, err := cli.AddID("song0005.ogg", 4); err != nil {
		t.Fatalf("Client.AddID(4) failed: %s", err)
	}

	attrs, err := cli.PlaylistInfo(-1, -1)
	if err != nil {
		t.Fatalf("Client.PlaylistInfo failed: %s", err)
	}
	var got []string
	for _, a := range attrs {
		got = append(got, a["file"])
	}
	want := []string{"song0004.ogg", "song0001.ogg", "song0003.ogg", "song0002.ogg", "song0005.ogg"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}
}

func TestAddIDFailures(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	for _, tc := range []struct {
		name     string
		uri      string
		pos      int
		wantCode ErrorCode
	}{
		{"invalid song", "no-such-song.ogg", -1, ErrorNoExist},
		{"position beyond the end", "song0001.ogg", 1, ErrorArg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, err := cli.AddID(tc.uri, tc.pos)
			var mpdErr Error
			if !errors.As(err, &mpdErr) || mpdErr.Code != tc.wantCode {
				t.Errorf("Client.AddID(%q, %d) = %d, %v, want error code %d", tc.uri, tc.pos, id, err, tc.wantCode)
			}
		})
	}

	// MPD errors don't affect the connection, and nothing has been added
	attrs, err := cli.PlaylistInfo(-1, -1)
	if err != nil {
		t.Fatalf("Client.PlaylistInfo failed: %s", err)
	}
	if len(attrs) != 0 {
		t.Errorf("queue has %d songs after failed AddID calls, want none", len(attrs))
	}
}

func TestAddIDAndDeleteID(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	id1, err := cli.AddID("song0042.ogg", -1)
	if err != nil {
		t.Fatalf("Client.AddID failed: %s\n", err)
	}
	id2, err := cli.AddID("song0042.ogg", -1)
	if err != nil {
		t.Fatalf("Client.AddID failed: %s\n", err)
	}
	if id1 == id2 {
		t.Fatalf("Client.AddID returned the same ID twice\n")
	}

	if err := cli.DeleteID(id1); err != nil {
		t.Fatalf("Client.DeleteID failed: %s\n", err)
	}
	err = cli.DeleteID(id1)
	if err == nil {
		t.Fatalf("Client.DeleteID did not fail on second delete of an ID\n")
	}
	mpdErr, ok := err.(Error)
	if !ok {
		t.Fatalf("Client.DeleteID did not fail with an mpd.Error\n")
	}
	if mpdErr.Code != ErrorNoExist {
		t.Fatalf("Unexpected error code: expected %d, got %d\n", ErrorNoExist, mpdErr.Code)
	}
	if err := cli.DeleteID(id2); err != nil {
		t.Fatalf("Client.DeleteID failed: %s\n", err)
	}
}

func TestResponseErrorHandling(t *testing.T) {
	cli := localDial(t)
	defer teardown(cli, t)

	for name, fn := range map[string]func() error{
		// “list” requires an argument
		"in readList":      func() error { _, err := cli.Command("list").Strings("file"); return err },
		"in readAttrsList": func() error { _, err := cli.PlaylistContents("does_not_exist"); return err },
		"in readAttrs":     func() error { _, err := cli.ReadComments(""); return err },
		"in readOKLine":    func() error { return cli.DeleteID(123) },
		"in Update":        func() error { _, err := cli.Update(""); return err },
		"in ListAllInfo":   func() error { _, err := cli.ListAllInfo(""); return err },
		"in ListInfo":      func() error { _, err := cli.ListInfo(""); return err },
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
	cli := localDial(t)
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
	cli := localDial(t)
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
	c := localDial(t)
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
	for _, uri := range []string{"/file/with/negative-length", "/file/with/huge-length", "/file/with/negative-size"} {
		t.Run(uri, func(t *testing.T) {
			c := localDial(t)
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
	cli := localDial(t)
	defer teardown(cli, t)

	// MPD reports the index of the failed command in a command list
	cl := cli.BeginCommandList()
	cl.Ping()
	cl.DeleteID(12345)
	var mpdErr Error
	if err := cl.End(); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorNoExist || mpdErr.CommandListIndex != 1 {
		t.Errorf("CommandList.End() = %#v, want ErrorNoExist at index 1", err)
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
	// A negative start with a non-negative end is an error everywhere, and so are both negative, except where that
	// means the whole queue. Errors are returned before anything is sent
	cli := localDial(t)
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
		check("Client.SetPriority", cli.SetPriority(1, r.start, r.end), true)
		check("Client.Delete", cli.Delete(r.start, r.end), true)
		check("Client.Move", cli.Move(r.start, r.end, 0), true)
		check("CommandList.Shuffle", cl.Shuffle(r.start, r.end), !wholeQueue)
		check("CommandList.SetPriority", cl.SetPriority(1, r.start, r.end), true)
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
	cli := localDial(t)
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
	library, err := cli.GetFiles()
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range library[:3] {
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
