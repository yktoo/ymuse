// Copyright 2026 Dmitry Kann. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/yktoo/ymuse/internal/mpd/mpdtest"
)

// TestWrappers_ProtocolLines checks the exact request lines every command wrapper sends, using the fake MPD's command
// log. The cases run in order on one connection, so each finds the queue and player state the previous ones left.
// Positions and ranges built by rangeArg go out quoted, which MPD accepts (the contract tests run them against it)
func TestWrappers_ProtocolLines(t *testing.T) {
	t.Parallel()
	srv := mpdtest.New(t)
	c, err := testDialer.Dial(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer teardown(c, t)

	// ignore drops a successful call's result
	ignore := func(_ any, err error) error { return err }
	tests := []struct {
		name string
		call func() error
		want []string
	}{
		{"Clear", c.Clear, []string{"clear"}},
		{"Add", func() error { return c.Add("song0000.ogg") }, []string{`add "song0000.ogg"`}},
		{"CommandList", func() error {
			cl := c.BeginCommandList()
			cl.Add("song0001.ogg")
			cl.FindAdd("Artist", `Artist 2`)
			cl.Status()
			return cl.End()
		}, []string{"command_list_ok_begin", `add "song0001.ogg"`, `findadd "Artist" "Artist 2"`, "status", "command_list_end"}},
		{"Status", func() error { return ignore(c.Status()) }, []string{"status"}},
		{"Stats", func() error { return ignore(c.Stats()) }, []string{"stats"}},
		{"PlaylistInfo all", func() error { return ignore(c.PlaylistInfo(-1, -1)) }, []string{"playlistinfo"}},
		{"PlaylistInfo one", func() error { return ignore(c.PlaylistInfo(1, -1)) }, []string{`playlistinfo "1"`}},
		{"PlaylistInfo range", func() error { return ignore(c.PlaylistInfo(0, 2)) }, []string{`playlistinfo "0:2"`}},
		{"Play", func() error { return c.Play(-1) }, []string{"play"}},
		{"Play position", func() error { return c.Play(1) }, []string{"play 1"}},
		{"CurrentSong", func() error { return ignore(c.CurrentSong()) }, []string{"currentsong"}},
		{"Pause", func() error { return c.Pause(true) }, []string{"pause 1"}},
		{"Resume", func() error { return c.Pause(false) }, []string{"pause 0"}},
		{"SeekCur", func() error { return c.SeekCur(2500*time.Millisecond, false) }, []string{"seekcur 2.500000"}},
		{"SeekCur relative", func() error { return c.SeekCur(time.Second, true) }, []string{"seekcur +1.000000"}},
		{"Next", c.Next, []string{"next"}},
		{"Previous", c.Previous, []string{"previous"}},
		{"Stop", c.Stop, []string{"stop"}},
		{"SetVolume", func() error { return c.SetVolume(30) }, []string{"setvol 30"}},
		{"Random", func() error { return c.Random(true) }, []string{"random 1"}},
		{"Repeat", func() error { return c.Repeat(false) }, []string{"repeat 0"}},
		{"Single", func() error { return c.Single(true) }, []string{"single 1"}},
		{"Consume", func() error { return c.Consume(false) }, []string{"consume 0"}},
		{"Move", func() error { return c.Move(0, 2, 1) }, []string{`move "0:2" 1`}},
		{"MoveID", func() error { return c.MoveID(0, 2) }, []string{"moveid 0 2"}},
		{"Shuffle", func() error { return c.Shuffle(-1, -1) }, []string{"shuffle"}},
		{"Shuffle range", func() error { return c.Shuffle(0, 2) }, []string{`shuffle "0:2"`}},
		{"PlaylistSave", func() error { return c.PlaylistSave(`my "list"`) }, []string{`save "my \"list\""`}},
		{"PlaylistAdd", func() error { return c.PlaylistAdd(`my "list"`, "song0003.ogg") }, []string{`playlistadd "my \"list\"" "song0003.ogg"`}},
		{"ListPlaylists", func() error { return ignore(c.ListPlaylists()) }, []string{"listplaylists"}},
		{"PlaylistContents", func() error { return ignore(c.PlaylistContents(`my "list"`)) }, []string{`listplaylistinfo "my \"list\""`}},
		{"PlaylistRename", func() error { return c.PlaylistRename(`my "list"`, "it's mine") }, []string{`rename "my \"list\"" "it\'s mine"`}},
		{"PlaylistLoad", func() error { return c.PlaylistLoad("it's mine", -1, -1) }, []string{`load "it\'s mine"`}},
		{"PlaylistLoad range", func() error { return c.PlaylistLoad("it's mine", 0, 1) }, []string{`load "it\'s mine" 0:1`}},
		{"PlaylistRemove", func() error { return c.PlaylistRemove("it's mine") }, []string{`rm "it\'s mine"`}},
		{"Delete", func() error { return c.Delete(1, -1) }, []string{`delete "1"`}},
		{"Delete range", func() error { return c.Delete(0, 2) }, []string{`delete "0:2"`}},
		{"Find", func() error { return ignore(c.Find("Artist", "Artist 1")) }, []string{`find "Artist" "Artist 1"`}},
		{"Search", func() error { return ignore(c.Search(`(Artist contains "tist 1")`)) }, []string{`search "(Artist contains \"tist 1\")"`}},
		{"List", func() error { return ignore(c.List("Artist", "Genre", "Rock")) }, []string{`list "Artist" "Genre" "Rock"`}},
		{"ListInfo", func() error { return ignore(c.ListInfo("song0001.ogg")) }, []string{`lsinfo "song0001.ogg"`}},
		{"ListOutputs", func() error { return ignore(c.ListOutputs()) }, []string{"outputs"}},
		{"EnableOutput", func() error { return c.EnableOutput(1) }, []string{"enableoutput 1"}},
		{"DisableOutput", func() error { return c.DisableOutput(0) }, []string{"disableoutput 0"}},
		{"Update", func() error { return ignore(c.Update("music")) }, []string{`update "music"`}},
		{"Rescan", func() error { return ignore(c.Rescan("music")) }, []string{`rescan "music"`}},
	}
	for _, tt := range tests {
		before := len(srv.Commands())
		if err := tt.call(); err != nil {
			t.Errorf("%s error = %v", tt.name, err)
		}
		if got := srv.Commands()[before:]; !slices.Equal(got, tt.want) {
			t.Errorf("%s sent %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestCommandList_ProtocolLines checks the request lines of every CommandList method. It runs on a fresh server, so
// that the song ID it moves is known: the first song added gets ID 0
func TestCommandList_ProtocolLines(t *testing.T) {
	t.Parallel()
	srv := mpdtest.New(t)
	c, err := testDialer.Dial(context.Background(), srv.Network(), srv.Addr())
	if err != nil {
		t.Fatalf("Dial() error = %v", err)
	}
	defer teardown(c, t)

	cl := c.BeginCommandList()
	cl.Clear()
	cl.Add("song0004.ogg")
	cl.FindAdd("Genre", "Jazz")
	if err := cl.Move(0, 2, 3); err != nil {
		t.Fatal(err)
	}
	cl.MoveID(0, 1)
	if err := cl.Delete(0, -1); err != nil {
		t.Fatal(err)
	}
	if err := cl.Shuffle(-1, -1); err != nil {
		t.Fatal(err)
	}
	if err := cl.Shuffle(1, 3); err != nil {
		t.Fatal(err)
	}
	cl.Play(-1)
	cl.Play(2)
	cl.CurrentSong()
	cl.Pause(true)
	cl.Pause(false)
	cl.Next()
	cl.Previous()
	cl.Stop()
	cl.SetVolume(70)
	cl.Random(false)
	cl.Repeat(true)
	cl.Single(false)
	cl.Consume(true)
	cl.PlaylistSave("cl")
	cl.PlaylistAdd("cl", "song0005.ogg")
	cl.PlaylistRename("cl", "cl2")
	cl.PlaylistLoad("cl2", -1, -1)
	cl.PlaylistLoad("cl2", 0, 1)
	cl.PlaylistRemove("cl2")
	cl.Update("music")
	cl.Status()
	if err := cl.End(); err != nil {
		t.Errorf("CommandList.End() error = %v", err)
	}
	want := []string{
		"command_list_ok_begin", "clear", `add "song0004.ogg"`, `findadd "Genre" "Jazz"`, "move 0:2 3", "moveid 0 1",
		"delete 0", "shuffle", "shuffle 1:3", "play", "play 2", "currentsong", "pause 1", "pause 0", "next",
		"previous", "stop", "setvol 70", "random 0", "repeat 1", "single 0", "consume 1", `save "cl"`,
		`playlistadd "cl" "song0005.ogg"`, `rename "cl" "cl2"`, `load "cl2"`, `load "cl2" 0:1`, `rm "cl2"`,
		`update "music"`, "status", "command_list_end",
	}
	if got := srv.Commands(); !slices.Equal(got, want) {
		t.Errorf("command list sent %q, want %q", got, want)
	}
}
