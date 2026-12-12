// Copyright 2026 Dmitry Kann. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

// Contract tests run the same scenarios against the fake MPD (mpdtest), always, and against a real MPD when
// YMUSE_REAL_MPD=1. The real MPD is started from the binary in YMUSE_MPD_BIN, or mpd on the PATH, with a generated
// library of FLAC files whose tags hold quotes, backslashes, apostrophes, non-ASCII text and repeated values. A case
// that mpdtest doesn't emulate yet names the gap in fakeGap: it's skipped against the fake, and still runs against
// the real MPD.

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yktoo/ymuse/internal/mpd/mpdtest"
)

// contractTrack is a song of the contract library
type contractTrack struct {
	file string
	secs int
	tags [][2]string // Tag name and value pairs, in file order. A tag may occur more than once
}

// tag returns the first value of the track's tag name, or "" if it has none
func (tr contractTrack) tag(name string) string {
	for _, kv := range tr.tags {
		if kv[0] == name {
			return kv[1]
		}
	}
	return ""
}

var contractLibrary = []contractTrack{
	{`rock/AC\DC - Live.flac`, 61, [][2]string{
		{"Artist", `AC\DC`}, {"Title", `Say "hi"`}, {"Album", "Live (1977)"}, {"Genre", "Rock"}, {"Date", "1980-07-25"}, {"Track", "3"}}},
	{`rock/Guns N' Roses - It's So Easy.flac`, 203, [][2]string{
		{"Artist", "Guns N' Roses"}, {"Title", "It's So Easy"}, {"Album", "Appetite"}, {"Genre", "Rock"}, {"Date", "1987"}, {"Track", "1"}}},
	{"rock/no artist.flac", 9, [][2]string{{"Title", "Nameless"}, {"Genre", "Rock"}}},
	{`rock/back\slash "quoted".flac`, 7, [][2]string{
		{"Artist", `Back"slash\`}, {"Title", "Edge"}, {"Album", "Edges"}, {"Genre", "Rock"}}},
	{"world/Мумий Тролль - Утекай.flac", 236, [][2]string{
		{"Artist", "Мумий Тролль"}, {"Title", "Утекай ♫"}, {"Album", "Морская"}, {"Genre", "World"}, {"Date", "1997"}}},
	{"world/duet.flac", 5, [][2]string{
		{"Artist", "One"}, {"Artist", "Two"}, {"Title", "Duet"}, {"Album", "Pairs"}, {"Genre", "World"}}},
}

// contractPlaylistFiles lists the playlist files in the contract library's music directory, with the URIs of their songs
var contractPlaylistFiles = map[string][]string{
	"mix.m3u":      {"world/duet.flac", "rock/no artist.flac"},
	"rock/mix.m3u": {"rock/no artist.flac"},
	"rock/mix.pls": {"world/duet.flac"},
}

// contractFiles returns the URIs of the contract library's tracks for which match returns true, sorted
func contractFiles(match func(contractTrack) bool) []string {
	var files []string
	for _, tr := range contractLibrary {
		if match(tr) {
			files = append(files, tr.file)
		}
	}
	slices.Sort(files)
	return files
}

// attrsFiles returns the sorted file attributes of attrs
func attrsFiles(attrs []Attrs) []string {
	files := make([]string, len(attrs))
	for i, a := range attrs {
		files[i] = a["file"]
	}
	slices.Sort(files)
	return files
}

// contractEnv is the server a contract case runs against, with a client connected to it
type contractEnv struct {
	network, addr string
	c             *Client
}

type contractCase struct {
	name    string
	fakeGap string // What mpdtest lacks to run this case; empty if it emulates everything the case needs
	run     func(t *testing.T, env contractEnv)
}

var contractCases = []contractCase{
	{
		name: "find by tags with special characters",
		run: func(t *testing.T, env contractEnv) {
			for _, tt := range []struct{ tag, value string }{
				{"Artist", `AC\DC`},
				{"Title", `Say "hi"`},
				{"Artist", "Guns N' Roses"},
				{"Artist", `Back"slash\`},
				{"Album", "Live (1977)"},
				{"Album", "Морская"},
				{"Title", "Утекай ♫"},
				{"Genre", "Rock"},
			} {
				attrs, err := env.c.Find(tt.tag, tt.value)
				if err != nil {
					t.Errorf("Find(%q, %q) error = %v", tt.tag, tt.value, err)
					continue
				}
				want := contractFiles(func(tr contractTrack) bool { return tr.tag(tt.tag) == tt.value })
				if got := attrsFiles(attrs); !slices.Equal(got, want) {
					t.Errorf("Find(%q, %q) files = %q, want %q", tt.tag, tt.value, got, want)
				}
				for _, a := range attrs {
					if a[tt.tag] != tt.value {
						t.Errorf("Find(%q, %q) returned %s = %q", tt.tag, tt.value, tt.tag, a[tt.tag])
					}
				}
			}
		},
	},
	{
		name: "find by a tag with several values",
		run: func(t *testing.T, env contractEnv) {
			want := []string{"world/duet.flac"}
			for _, artist := range []string{"One", "Two"} {
				attrs, err := env.c.Find("Artist", artist)
				if err != nil {
					t.Fatalf("Find(Artist, %q) error = %v", artist, err)
				}
				if got := attrsFiles(attrs); !slices.Equal(got, want) {
					t.Errorf("Find(Artist, %q) files = %q, want %q", artist, got, want)
				}
				// MPD sends one line per value, in the file's order, and Attrs joins them
				if a := attrs[0]["Artist"]; a != "One; Two" {
					t.Errorf("Find(Artist, %q) returned Artist = %q, want %q", artist, a, "One; Two")
				}
			}
		},
	},
	{
		name: "list a directory with lsinfo",
		run: func(t *testing.T, env contractEnv) {
			// The root holds the directories and the stored playlists
			if err := env.c.PlaylistSave("lsinfo"); err != nil {
				t.Fatalf("PlaylistSave() error = %v", err)
			}
			defer func() { _ = env.c.PlaylistRemove("lsinfo") }()
			root, err := env.c.ListInfo("")
			if err != nil {
				t.Fatalf(`ListInfo("") error = %v`, err)
			}
			var dirs, playlists []string
			for _, a := range root {
				if d, ok := a["directory"]; ok {
					dirs = append(dirs, d)
				}
				if p, ok := a["playlist"]; ok {
					playlists = append(playlists, p)
				}
			}
			if want := []string{"rock", "world"}; !slices.Equal(dirs, want) {
				t.Errorf(`ListInfo("") directories = %q, want %q`, dirs, want)
			}
			if !slices.Contains(playlists, "lsinfo") {
				t.Errorf(`ListInfo("") playlists = %q, want them to include "lsinfo"`, playlists)
			}

			// Keys are lowercased, and a tag with several values keeps them all
			world, err := env.c.ListInfo("world")
			if err != nil {
				t.Fatalf(`ListInfo("world") error = %v`, err)
			}
			if got, want := attrsFiles(world), contractFiles(func(tr contractTrack) bool { return strings.HasPrefix(tr.file, "world/") }); !slices.Equal(got, want) {
				t.Fatalf(`ListInfo("world") files = %q, want %q`, got, want)
			}
			for _, a := range world {
				if a["file"] == "world/duet.flac" && a["artist"] != "One; Two" {
					t.Errorf(`ListInfo("world"): duet's artist = %q, want "One; Two"`, a["artist"])
				}
			}

			// A song lists itself, and a missing directory is an error
			song, err := env.c.ListInfo("world/duet.flac")
			if err != nil || len(song) != 1 || song[0]["file"] != "world/duet.flac" || song[0]["duration"] == "" {
				t.Errorf(`ListInfo("world/duet.flac") = %v, %v, want the song with its duration`, song, err)
			}
			var mpdErr Error
			if _, err := env.c.ListInfo("nowhere"); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorNoExist {
				t.Errorf(`ListInfo("nowhere") error = %v, want ErrorNoExist`, err)
			}
		},
	},
	{
		name: "next and previous while stopped",
		run: func(t *testing.T, env contractEnv) {
			for _, file := range contractFiles(func(contractTrack) bool { return true })[:2] {
				if err := env.c.Add(file); err != nil {
					t.Fatalf("Add(%q) error = %v", file, err)
				}
			}
			if err := env.c.Stop(); err != nil {
				t.Fatalf("Stop() error = %v", err)
			}
			for name, fn := range map[string]func() error{"Next": env.c.Next, "Previous": env.c.Previous} {
				var mpdErr Error
				if err := fn(); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorPlayerSync {
					t.Errorf("%s() while stopped error = %v, want ErrorPlayerSync", name, err)
				}
			}
		},
	},
	{
		name: "add and list URIs with special characters",
		run: func(t *testing.T, env contractEnv) {
			for _, tr := range contractLibrary {
				if err := env.c.Add(tr.file); err != nil {
					t.Errorf("Add(%q) error = %v", tr.file, err)
				}
			}
			attrs, err := env.c.PlaylistInfo(-1, -1)
			if err != nil {
				t.Fatalf("PlaylistInfo() error = %v", err)
			}
			got := make([]string, len(attrs))
			for i, a := range attrs {
				got[i] = a["file"]
			}
			want := contractFiles(func(contractTrack) bool { return true })
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Errorf("queue files = %q, want %q", got, want)
			}
		},
	},
	{
		name: "findadd queues matching songs",
		run: func(t *testing.T, env contractEnv) {
			cl := env.c.BeginCommandList()
			cl.FindAdd("Genre", "Rock")
			if err := cl.End(); err != nil {
				t.Fatalf("FindAdd(Genre, Rock) error = %v", err)
			}
			attrs, err := env.c.PlaylistInfo(-1, -1)
			if err != nil {
				t.Fatalf("PlaylistInfo() error = %v", err)
			}
			want := contractFiles(func(tr contractTrack) bool { return tr.tag("Genre") == "Rock" })
			if got := attrsFiles(attrs); !slices.Equal(got, want) {
				t.Errorf("queue files = %q, want %q", got, want)
			}
		},
	},
	{
		name: "list tag values with a filter",
		run: func(t *testing.T, env contractEnv) {
			for _, tt := range []struct {
				args []string
				want []string
			}{
				{[]string{"Album", "Artist", `AC\DC`}, []string{"Live (1977)"}},
				{[]string{"Album", "Artist", `Back"slash\`}, []string{"Edges"}},
				{[]string{"Title", "Album", "Морская"}, []string{"Утекай ♫"}},
				{[]string{"Album", "Genre", "World"}, []string{"Pairs", "Морская"}},
				{[]string{"Artist", "Album", "Pairs"}, []string{"One", "Two"}},
				{[]string{"Artist", "Genre", "Rock"}, []string{"", `AC\DC`, `Back"slash\`, "Guns N' Roses"}},
				{[]string{"Genre", "(Artist == \"One\")"}, []string{"World"}},
			} {
				got, err := env.c.List(tt.args...)
				if err != nil {
					t.Errorf("List(%q) error = %v", tt.args, err)
					continue
				}
				slices.Sort(got) // MPD's order depends on its collation
				if !slices.Equal(got, tt.want) {
					t.Errorf("List(%q) = %q, want %q", tt.args, got, tt.want)
				}
			}
		},
	},
	{
		name: "search with escaped filter expressions",
		run: func(t *testing.T, env contractEnv) {
			for _, tt := range []struct {
				filter string
				want   []string
			}{
				{`(Title contains "say \"HI")`, []string{`rock/AC\DC - Live.flac`}},
				{`(Artist contains "ac\\dc")`, []string{`rock/AC\DC - Live.flac`}},
				{`(Artist contains "slash\\")`, []string{`rock/back\slash "quoted".flac`}},
				{`(Artist contains "n' r")`, []string{`rock/Guns N' Roses - It's So Easy.flac`}},
				{`(Title contains "утекай")`, []string{"world/Мумий Тролль - Утекай.flac"}},
				{`(any contains "nothing like this")`, nil},
			} {
				attrs, err := env.c.Search(tt.filter)
				if err != nil {
					t.Errorf("Search(%q) error = %v", tt.filter, err)
					continue
				}
				if got := attrsFiles(attrs); !slices.Equal(got, tt.want) {
					t.Errorf("Search(%q) files = %q, want %q", tt.filter, got, tt.want)
				}
			}
		},
	},
	{
		name: "playlistinfo fields",
		run: func(t *testing.T, env contractEnv) {
			tr := contractLibrary[0]
			if err := env.c.Add(tr.file); err != nil {
				t.Fatalf("Add() error = %v", err)
			}
			attrs, err := env.c.PlaylistInfo(-1, -1)
			if err != nil || len(attrs) != 1 {
				t.Fatalf("PlaylistInfo() = %v, %v, want one song", attrs, err)
			}
			a := attrs[0]
			for _, key := range []string{"file", "Pos", "Id", "Time", "duration", "Artist", "Title", "Album", "Genre", "Date", "Track"} {
				if _, ok := a[key]; !ok {
					t.Errorf("PlaylistInfo() song lacks %q: %v", key, a)
				}
			}
			if a["Pos"] != "0" || a["Time"] != strconv.Itoa(tr.secs) || a["Date"] != tr.tag("Date") {
				t.Errorf("PlaylistInfo() song = %v, want Pos 0, Time %d, Date %s", a, tr.secs, tr.tag("Date"))
			}
		},
	},
	{
		name: "status fields",
		run: func(t *testing.T, env contractEnv) {
			for _, tr := range contractLibrary[:2] {
				if err := env.c.Add(tr.file); err != nil {
					t.Fatalf("Add(%q) error = %v", tr.file, err)
				}
			}
			st, err := env.c.Status()
			if err != nil {
				t.Fatalf("Status() error = %v", err)
			}
			for _, key := range []string{"state", "playlist", "playlistlength", "repeat", "random", "single", "consume"} {
				if _, ok := st[key]; !ok {
					t.Errorf("Status() lacks %q: %v", key, st)
				}
			}
			if st["state"] != "stop" || st["playlistlength"] != "2" {
				t.Errorf("Status() = %v, want state stop and playlistlength 2", st)
			}
		},
	},
	{
		name: "idle reports changes by subsystem",
		run: func(t *testing.T, env contractEnv) {
			c, file := env.c, contractLibrary[0].file
			for _, tt := range []struct {
				name, subsystem string
				action          func() error
			}{
				{"add", "playlist", func() error { return c.Add(file) }},
				{"move", "playlist", func() error {
					if err := c.Add(file); err != nil {
						return err
					}
					return c.Move(0, 1, 1)
				}},
				{"clear", "playlist", c.Clear},
				{"findadd", "playlist", func() error {
					cl := c.BeginCommandList()
					cl.FindAdd("Genre", "World")
					return cl.End()
				}},
				{"save", "stored_playlist", func() error { return c.PlaylistSave("contract idle") }},
				{"rm", "stored_playlist", func() error { return c.PlaylistRemove("contract idle") }},
				{"setvol", "mixer", func() error { return c.SetVolume(30) }},
				{"random", "options", func() error { return c.Random(true) }},
				{"random off", "options", func() error { return c.Random(false) }},
			} {
				t.Run(tt.name, func(t *testing.T) {
					w, err := testDialer.Watch(context.Background(), env.network, env.addr, tt.subsystem)
					if err != nil {
						t.Fatalf("Watch() error = %v", err)
					}
					defer teardown(w, t)
					if err := tt.action(); err != nil {
						t.Fatalf("%s error = %v", tt.name, err)
					}
					wantEvent(t, w, tt.subsystem)
				})
			}
		},
	},
	{
		name: "find and search with filter expressions",
		run: func(t *testing.T, env contractEnv) {
			for _, tt := range []struct {
				search bool
				args   []string
				want   []string
			}{
				{false, []string{`(Artist == "AC\\DC")`}, []string{`rock/AC\DC - Live.flac`}},
				{false, []string{`(Artist == "ac\\dc")`}, nil},
				{true, []string{`(Artist == "ac\\dc")`}, []string{`rock/AC\DC - Live.flac`}},
				{false, []string{`((Genre == "Rock") AND (Artist != "AC\\DC"))`}, contractFiles(func(tr contractTrack) bool {
					return tr.tag("Genre") == "Rock" && tr.tag("Artist") != `AC\DC`
				})},
				{false, []string{"Artist", ""}, []string{"rock/no artist.flac"}},
				{true, []string{"Title", "EASY"}, []string{"rock/Guns N' Roses - It's So Easy.flac"}},
				{true, []string{`(any contains "flac")`}, nil},
				{true, []string{`(file contains "duet")`}, []string{"world/duet.flac"}},
			} {
				find := env.c.Find
				if tt.search {
					find = env.c.Search
				}
				attrs, err := find(tt.args...)
				if err != nil {
					t.Errorf("find/search(%q) error = %v", tt.args, err)
					continue
				}
				if got := attrsFiles(attrs); !slices.Equal(got, tt.want) {
					t.Errorf("search %v (%q) files = %q, want %q", tt.search, tt.args, got, tt.want)
				}
			}
			var mpdErr Error
			if _, err := env.c.Search(`(Foo contains "x")`); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorArg {
				t.Errorf("Search() with an unknown tag = %#v, want ErrorArg", err)
			}
		},
	},
	{
		name: "queue edits by position and ID",
		run: func(t *testing.T, env contractEnv) {
			files := make([]string, 4)
			for i := range files {
				files[i] = contractLibrary[i].file
				if err := env.c.Add(files[i]); err != nil {
					t.Fatalf("Add() error = %v", err)
				}
			}
			queue := func() (got []string, ids []int) {
				t.Helper()
				attrs, err := env.c.PlaylistInfo(-1, -1)
				if err != nil {
					t.Fatalf("PlaylistInfo() error = %v", err)
				}
				for i, a := range attrs {
					if a["Pos"] != strconv.Itoa(i) {
						t.Errorf("song %d has Pos %q", i, a["Pos"])
					}
					id, _ := strconv.Atoi(a["Id"])
					got, ids = append(got, a["file"]), append(ids, id)
				}
				return
			}
			check := func(step string, want ...int) []int {
				t.Helper()
				got, ids := queue()
				var wantFiles []string
				for _, i := range want {
					wantFiles = append(wantFiles, files[i])
				}
				if !slices.Equal(got, wantFiles) {
					t.Errorf("after %s, queue = %q, want %q", step, got, wantFiles)
				}
				return ids
			}
			if err := env.c.Move(0, 2, 1); err != nil {
				t.Fatalf("Move(0, 2, 1) error = %v", err)
			}
			ids := check("move 0:2 1", 2, 0, 1, 3)
			if err := env.c.MoveID(ids[3], 0); err != nil {
				t.Fatalf("MoveID() error = %v", err)
			}
			ids = check("moveid", 3, 2, 0, 1)
			if err := env.c.Command("deleteid %d", ids[1]).OK(); err != nil {
				t.Fatalf("deleteid error = %v", err)
			}
			check("deleteid", 3, 0, 1)
			if err := env.c.Delete(1, 3); err != nil {
				t.Fatalf("Delete(1, 3) error = %v", err)
			}
			check("delete 1:3", 3)

			// Errors
			var mpdErr Error
			if err := env.c.Move(3, 4, 0); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorArg {
				t.Errorf("Move() beyond the queue = %#v, want ErrorArg", err)
			}
			if err := env.c.MoveID(99999, 0); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorNoExist {
				t.Errorf("MoveID() of a missing ID = %#v, want ErrorNoExist", err)
			}
			if err := env.c.Command("deleteid 99999").OK(); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorNoExist {
				t.Errorf("deleteid of a missing ID = %#v, want ErrorNoExist", err)
			}
		},
	},
	{
		name: "options and volume",
		run: func(t *testing.T, env contractEnv) {
			c := env.c
			status := func() Attrs {
				t.Helper()
				st, err := c.Status()
				if err != nil {
					t.Fatalf("Status() error = %v", err)
				}
				return st
			}
			for _, on := range []bool{true, false} {
				for name, set := range map[string]func(bool) error{"repeat": c.Repeat, "random": c.Random, "single": c.Single, "consume": c.Consume} {
					if err := set(on); err != nil {
						t.Fatalf("%s(%v) error = %v", name, on, err)
					}
				}
				want := map[bool]string{true: "1", false: "0"}[on]
				st := status()
				for _, name := range []string{"repeat", "random", "single", "consume"} {
					if st[name] != want {
						t.Errorf("after setting options to %v, status %s = %q", on, name, st[name])
					}
				}
			}
			if err := c.SetVolume(42); err != nil {
				t.Fatalf("SetVolume(42) error = %v", err)
			}
			if v := status()["volume"]; v != "42" {
				t.Errorf("volume = %q, want 42", v)
			}
			var mpdErr Error
			if err := c.SetVolume(101); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorArg {
				t.Errorf("SetVolume(101) = %#v, want ErrorArg", err)
			}
			if err := c.Command("random 2").OK(); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorArg {
				t.Errorf("random 2 = %#v, want ErrorArg", err)
			}
			if err := c.SeekCur(time.Second, false); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorPlayerSync {
				t.Errorf("SeekCur() while stopped = %#v, want ErrorPlayerSync", err)
			}
		},
	},
	{
		name: "stored playlists",
		run: func(t *testing.T, env contractEnv) {
			c := env.c
			const name, renamed = `contract "list"`, "contract ✓"
			for _, tr := range contractLibrary[:2] {
				if err := c.Add(tr.file); err != nil {
					t.Fatalf("Add() error = %v", err)
				}
			}
			if err := c.PlaylistSave(name); err != nil {
				t.Fatalf("PlaylistSave() error = %v", err)
			}
			var mpdErr Error
			if err := c.PlaylistSave(name); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorExist {
				t.Errorf("PlaylistSave() of an existing name = %#v, want ErrorExist", err)
			}
			if err := c.PlaylistAdd(name, contractLibrary[2].file); err != nil {
				t.Fatalf("PlaylistAdd() error = %v", err)
			}
			if err := c.PlaylistRename(name, renamed); err != nil {
				t.Fatalf("PlaylistRename() error = %v", err)
			}
			attrs, err := c.PlaylistContents(renamed)
			if err != nil {
				t.Fatalf("PlaylistContents() error = %v", err)
			}
			want := []string{contractLibrary[0].file, contractLibrary[1].file, contractLibrary[2].file}
			got := make([]string, len(attrs))
			for i, a := range attrs {
				got[i] = a["file"]
			}
			if !slices.Equal(got, want) {
				t.Errorf("PlaylistContents() files = %q, want %q", got, want)
			}
			lists, err := c.ListPlaylists()
			if err != nil {
				t.Fatalf("ListPlaylists() error = %v", err)
			}
			if !slices.ContainsFunc(lists, func(a Attrs) bool { return a["playlist"] == renamed }) ||
				slices.ContainsFunc(lists, func(a Attrs) bool { return a["playlist"] == name }) {
				t.Errorf("ListPlaylists() = %v, want %q and not %q", lists, renamed, name)
			}
			if err := c.Clear(); err != nil {
				t.Fatal(err)
			}
			if err := c.PlaylistLoad(renamed, -1, -1); err != nil {
				t.Fatalf("PlaylistLoad() error = %v", err)
			}
			if queue, err := c.PlaylistInfo(-1, -1); err != nil || len(queue) != 3 {
				t.Errorf("queue after PlaylistLoad() = %v, %v, want 3 songs", queue, err)
			}
			if err := c.PlaylistLoad(renamed, 1, 3); err != nil {
				t.Fatalf("PlaylistLoad(1, 3) error = %v", err)
			}
			if queue, err := c.PlaylistInfo(3, -1); err != nil || len(queue) != 1 || queue[0]["file"] != want[1] {
				t.Errorf("song 3 after PlaylistLoad(1, 3) = %v, %v, want %q", queue, err, want[1])
			}
			if queue, err := c.PlaylistInfo(-1, -1); err != nil || len(queue) != 5 {
				t.Errorf("queue after PlaylistLoad(1, 3) = %d songs, %v, want 5", len(queue), err)
			}
			if err := c.PlaylistRemove(renamed); err != nil {
				t.Fatalf("PlaylistRemove() error = %v", err)
			}
			if err := c.PlaylistRemove(renamed); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorNoExist {
				t.Errorf("PlaylistRemove() of a missing playlist = %#v, want ErrorNoExist", err)
			}
		},
	},
	{
		name: "playlist files in the music directory",
		run: func(t *testing.T, env contractEnv) {
			c := env.c
			for uri, want := range contractPlaylistFiles {
				// The containing directory lists the file by its full URI
				dir := strings.TrimSuffix(path.Dir(uri), ".")
				entries, err := c.ListInfo(dir)
				if err != nil {
					t.Fatalf("ListInfo(%q) error = %v", dir, err)
				}
				if !slices.ContainsFunc(entries, func(a Attrs) bool { return a["playlist"] == uri }) {
					t.Errorf("ListInfo(%q) = %v, want it to include playlist %q", dir, entries, uri)
				}

				// That URI allows to fetch and load it
				want = slices.Sorted(slices.Values(want))
				if attrs, err := c.PlaylistContents(uri); err != nil || !slices.Equal(attrsFiles(attrs), want) {
					t.Errorf("PlaylistContents(%q) = %v, %v, want %q", uri, attrs, err, want)
				}
				if err := c.Clear(); err != nil {
					t.Fatal(err)
				}
				if err := c.PlaylistLoad(uri, -1, -1); err != nil {
					t.Errorf("PlaylistLoad(%q) error = %v", uri, err)
				}
				if queue, err := c.PlaylistInfo(-1, -1); err != nil || !slices.Equal(attrsFiles(queue), want) {
					t.Errorf("queue after PlaylistLoad(%q) = %v, %v, want %q", uri, queue, err, want)
				}
			}

			// The name alone doesn't, and the files aren't stored playlists
			var mpdErr Error
			if err := c.PlaylistLoad("mix", -1, -1); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorNoExist {
				t.Errorf("PlaylistLoad(mix) error = %#v, want ErrorNoExist", err)
			}
			if lists, err := c.ListPlaylists(); err != nil || len(lists) != 0 {
				t.Errorf("ListPlaylists() = %v, %v, want none", lists, err)
			}
			if err := c.PlaylistRemove("mix.m3u"); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorNoExist {
				t.Errorf("PlaylistRemove(mix.m3u) error = %#v, want ErrorNoExist", err)
			}
		},
	},
	{
		name: "stats",
		run: func(t *testing.T, env contractEnv) {
			st, err := env.c.Stats()
			if err != nil {
				t.Fatalf("Stats() error = %v", err)
			}
			artists, albums := map[string]bool{}, map[string]bool{}
			playtime := 0
			for _, tr := range contractLibrary {
				for _, kv := range tr.tags {
					switch kv[0] {
					case "Artist":
						artists[kv[1]] = true
					case "Album":
						albums[kv[1]] = true
					}
				}
				playtime += tr.secs
			}
			want := map[string]string{
				"songs":       strconv.Itoa(len(contractLibrary)),
				"artists":     strconv.Itoa(len(artists)),
				"albums":      strconv.Itoa(len(albums)),
				"db_playtime": strconv.Itoa(playtime),
			}
			for key, v := range want {
				if st[key] != v {
					t.Errorf("Stats() %s = %q, want %q", key, st[key], v)
				}
			}
			for _, key := range []string{"uptime", "playtime", "db_update"} {
				if _, ok := st[key]; !ok {
					t.Errorf("Stats() lacks %q: %v", key, st)
				}
			}
		},
	},
	{
		name: "a missing URI is reported as not existing",
		run: func(t *testing.T, env contractEnv) {
			var mpdErr Error
			if err := env.c.Add("no/such/file.flac"); !errors.As(err, &mpdErr) || mpdErr.Code != ErrorNoExist {
				t.Errorf("Add() = %#v, want ErrorNoExist", err)
			}
		},
	},
	{
		name: "an ACK inside a command list",
		run: func(t *testing.T, env contractEnv) {
			cl := env.c.BeginCommandList()
			cl.Status()
			cl.Add("no/such/file.flac")
			cl.Status()
			var mpdErr Error
			err := cl.End()
			if !errors.As(err, &mpdErr) || mpdErr.Code != ErrorNoExist || mpdErr.CommandListIndex != 1 || mpdErr.CommandName != "add" {
				t.Errorf("CommandList.End() = %#v, want ErrorNoExist from add at index 1", err)
			}
			if _, err := env.c.Status(); err != nil {
				t.Errorf("Status() after the failed command list = %v", err)
			}
		},
	},
}

func TestContract(t *testing.T) {
	t.Run("fake", func(t *testing.T) {
		songs := make([]mpdtest.Song, len(contractLibrary))
		for i, tr := range contractLibrary {
			songs[i] = mpdtest.Song{File: tr.file, Duration: tr.secs}
			for _, kv := range tr.tags {
				songs[i].Tags = append(songs[i].Tags, mpdtest.Tag{Name: kv[0], Value: kv[1]})
			}
		}
		opts := []mpdtest.Option{mpdtest.Library(songs...)}
		for uri, files := range contractPlaylistFiles {
			opts = append(opts, mpdtest.PlaylistFile(uri, files...))
		}
		srv := mpdtest.New(t, opts...)
		runContract(t, srv.Network(), srv.Addr(), true)
	})
	t.Run("real", func(t *testing.T) {
		if os.Getenv("YMUSE_REAL_MPD") != "1" {
			t.Skip("set YMUSE_REAL_MPD=1 to run against a real MPD")
		}
		network, addr := startRealMPD(t)
		runContract(t, network, addr, false)
	})
}

// runContract runs every contract case against the server at addr, clearing the queue before each
func runContract(t *testing.T, network, addr string, fake bool) {
	c, err := testDialer.Dial(context.Background(), network, addr)
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer teardown(c, t)
	for _, cc := range contractCases {
		t.Run(cc.name, func(t *testing.T) {
			if fake && cc.fakeGap != "" {
				t.Skipf("not emulated by mpdtest: %s", cc.fakeGap)
			}
			if err := c.Clear(); err != nil {
				t.Fatalf("Clear() error = %v", err)
			}
			cc.run(t, contractEnv{network: network, addr: addr, c: c})
		})
	}
}

// startRealMPD starts a real MPD serving the contract library on a free local port, and stops it when the test ends
func startRealMPD(t *testing.T) (network, addr string) {
	t.Helper()
	bin := os.Getenv("YMUSE_MPD_BIN")
	if bin == "" {
		bin = "mpd"
	}
	bin, err := exec.LookPath(bin)
	if err != nil {
		t.Fatalf("YMUSE_REAL_MPD=1, but there's no MPD binary: %v", err)
	}

	// Write the library
	dir := t.TempDir()
	musicDir := filepath.Join(dir, "music")
	for _, tr := range contractLibrary {
		path := filepath.Join(musicDir, filepath.FromSlash(tr.file))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, flacFile(tr.secs, tr.tags), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	for uri, files := range contractPlaylistFiles {
		// Entries are relative to the playlist's directory
		var sb strings.Builder
		if path.Ext(uri) == ".pls" {
			fmt.Fprintf(&sb, "[playlist]\nNumberOfEntries=%d\n", len(files))
		}
		for i, file := range files {
			entry, err := filepath.Rel(filepath.Dir(filepath.FromSlash(uri)), filepath.FromSlash(file))
			if err != nil {
				t.Fatal(err)
			}
			if path.Ext(uri) == ".pls" {
				entry = fmt.Sprintf("File%d=%s", i+1, entry)
			}
			fmt.Fprintln(&sb, entry)
		}
		if err := os.WriteFile(filepath.Join(musicDir, filepath.FromSlash(uri)), []byte(sb.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Mkdir(filepath.Join(dir, "playlists"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Find a free port. Another process could grab it before MPD binds it, which only makes the test fail
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr = ln.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	_ = ln.Close()

	conf := filepath.Join(dir, "mpd.conf")
	confText := fmt.Sprintf(`music_directory %q
db_file %q
playlist_directory %q
bind_to_address "127.0.0.1"
port "%s"
zeroconf_enabled "no"
audio_output {
	type "null"
	name "null"
	mixer_type "software"
}
`, musicDir, filepath.Join(dir, "db"), filepath.Join(dir, "playlists"), port)
	if err := os.WriteFile(conf, []byte(confText), 0o644); err != nil {
		t.Fatal(err)
	}

	// Start MPD, logging to a file shown if the test fails
	logPath := filepath.Join(dir, "mpd.log")
	logFile, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "--no-daemon", "--stderr", conf)
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting %s failed: %v", bin, err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = logFile.Close()
		if t.Failed() {
			if log, err := os.ReadFile(logPath); err == nil {
				t.Logf("MPD log:\n%s", log)
			}
		}
	})

	// Wait for MPD to accept connections, then index the library
	var c *Client
	mpdtest.Eventually(t, 10*time.Second, "MPD to accept connections", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		c, err = testDialer.Dial(ctx, "tcp", addr)
		return err == nil
	})
	defer teardown(c, t)
	if _, err := c.Update(""); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	mpdtest.Eventually(t, 10*time.Second, "MPD to index the library", func() bool {
		st, err := c.Status()
		if err != nil {
			t.Fatalf("Status() error = %v", err)
		}
		_, updating := st["updating_db"]
		return !updating
	})
	if files, err := c.List("file"); err != nil || len(files) != len(contractLibrary) {
		t.Fatalf("List(file) = %q, %v, want %d files", files, err, len(contractLibrary))
	}
	return "tcp", addr
}

// flacFile returns a FLAC file with no audio frames: just a STREAMINFO block for a mono 16-bit 44.1 kHz stream secs
// seconds long, and a Vorbis comment block with the tags. MPD reads the tags and the duration from those
func flacFile(secs int, tags [][2]string) []byte {
	const sampleRate = 44100
	b := []byte("fLaC")

	// STREAMINFO: block sizes, unknown frame sizes, then sample rate (20 bits), channels-1 (3), bits per sample-1 (5)
	// and total samples (36), and an all-zero MD5
	info := make([]byte, 34)
	binary.BigEndian.PutUint16(info[0:], 4096)
	binary.BigEndian.PutUint16(info[2:], 4096)
	binary.BigEndian.PutUint64(info[10:], sampleRate<<44|15<<36|uint64(sampleRate*secs))
	b = append(b, 0, 0, 0, byte(len(info)))
	b = append(b, info...)

	// VORBIS_COMMENT, the last block: little-endian lengths, unlike the rest of FLAC
	vendor := "ymuse contract test"
	vc := binary.LittleEndian.AppendUint32(nil, uint32(len(vendor)))
	vc = append(vc, vendor...)
	vc = binary.LittleEndian.AppendUint32(vc, uint32(len(tags)))
	for _, kv := range tags {
		name := kv[0]
		if name == "Track" {
			name = "TRACKNUMBER"
		}
		comment := name + "=" + kv[1]
		vc = binary.LittleEndian.AppendUint32(vc, uint32(len(comment)))
		vc = append(vc, comment...)
	}
	b = append(b, 0x80|4, byte(len(vc)>>16), byte(len(vc)>>8), byte(len(vc)))
	return append(b, vc...)
}
