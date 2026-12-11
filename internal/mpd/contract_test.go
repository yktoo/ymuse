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
	"path/filepath"
	"slices"
	"strconv"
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
	{`rock/back\slash "quoted".flac`, 7, [][2]string{
		{"Artist", `Back"slash\`}, {"Title", "Edge"}, {"Album", "Edges"}, {"Genre", "Rock"}}},
	{"world/Мумий Тролль - Утекай.flac", 236, [][2]string{
		{"Artist", "Мумий Тролль"}, {"Title", "Утекай ♫"}, {"Album", "Морская"}, {"Genre", "World"}, {"Date", "1997"}}},
	{"world/duet.flac", 5, [][2]string{
		{"Artist", "One"}, {"Artist", "Two"}, {"Title", "Duet"}, {"Album", "Pairs"}, {"Genre", "World"}}},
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
		name:    "find by a tag with several values",
		fakeGap: "a song has a single value per tag",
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
				// MPD sends one line per value, and Attrs keeps a single one of them
				if a := attrs[0]["Artist"]; a != "One" && a != "Two" {
					t.Errorf("Find(Artist, %q) returned Artist = %q", artist, a)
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
		name:    "list tag values with a filter",
		fakeGap: "list supports only the file tag, without filters",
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
		name:    "search with escaped filter expressions",
		fakeGap: "no search command",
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
		name:    "playlistinfo fields",
		fakeGap: "playlistinfo returns only the file",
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
		name:    "status fields",
		fakeGap: "status returns only the state",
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
		name:    "idle reports queue changes",
		fakeGap: "add doesn't emit the playlist subsystem",
		run: func(t *testing.T, env contractEnv) {
			w, err := testDialer.Watch(context.Background(), env.network, env.addr, "playlist")
			if err != nil {
				t.Fatalf("Watch() error = %v", err)
			}
			defer teardown(w, t)
			if err := env.c.Add(contractLibrary[0].file); err != nil {
				t.Fatalf("Add() error = %v", err)
			}
			wantEvent(t, w, "playlist")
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
			songs[i] = mpdtest.Song{File: tr.file, Tags: map[string]string{}}
			for _, kv := range tr.tags {
				songs[i].Tags[kv[0]] = kv[1] // A repeated tag keeps its last value
			}
		}
		srv := mpdtest.New(t, mpdtest.Library(songs...))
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
bind_to_address "127.0.0.1"
port "%s"
zeroconf_enabled "no"
audio_output {
	type "null"
	name "null"
}
`, musicDir, filepath.Join(dir, "db"), port)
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
	waitFor(t, 10*time.Second, "MPD to accept connections", func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		c, err = testDialer.Dial(ctx, "tcp", addr)
		return err == nil
	})
	defer teardown(c, t)
	if _, err := c.Update(""); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	waitFor(t, 10*time.Second, "MPD to index the library", func() bool {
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

// waitFor polls cond until it returns true, failing the test if that takes longer than d
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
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
