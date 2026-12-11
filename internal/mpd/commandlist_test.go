// Copyright 2013 The GoMPD Authors. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

import (
	"fmt"
	"slices"
	"testing"
)

func TestCurrentSongPromise(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	cmdl := cli.BeginCommandList()

	pa := cmdl.CurrentSong()

	if err := cmdl.End(); err != nil {
		t.Errorf("CommandList.End failed: %s", err)
	}

	if _, err := pa.Value(); err != nil {
		t.Errorf("Promise did not compute: %s", err)
	}

}

func TestCommandList(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	// Normal command list: next and previous need playback
	cmdl := cli.BeginCommandList()
	for _, file := range libraryFiles(t, cli, 3) {
		cmdl.Add(file)
	}
	cmdl.Play(0)
	cmdl.Next()
	cmdl.Next()
	cmdl.Next()

	if err := cmdl.End(); err != nil {
		t.Errorf("CommandList.End failed: %s", err)
	}

	// Test empty command list:
	cmdl2 := cli.BeginCommandList()
	if err := cmdl2.End(); err != nil {
		t.Errorf("CommandList.End failed: %s", err)
	}

	// Reuse old comandlist (should work):
	cmdl.Previous()
	cmdl.Previous()
	cmdl.Previous()
	if err := cmdl.End(); err != nil {
		t.Errorf("CommandList.End failed: %s", err)
	}

}

func TestCommandList_FindAdd(t *testing.T) {
	t.Parallel()
	cli, _ := newClient(t)
	defer teardown(cli, t)

	// The fake library has 100 songs: even ones are Rock, odd ones Jazz; song i is by "Artist i%5", unless i%10 == 9
	queueFiles := func() []string {
		t.Helper()
		attrs, err := cli.PlaylistInfo(-1, -1)
		if err != nil {
			t.Fatalf("PlaylistInfo() failed: %v", err)
		}
		var files []string
		for _, a := range attrs {
			files = append(files, a["file"])
		}
		return files
	}

	tests := []struct {
		name string
		args []string
		want []string
	}{
		{"one tag", []string{"artist", "Artist 3"}, songs(3, 8, 13, 18, 23, 28, 33, 38, 43, 48, 53, 58, 63, 68, 73, 78, 83, 88, 93, 98)},
		{"tag names are case-insensitive", []string{"ARTIST", "Artist 3"}, songs(3, 8, 13, 18, 23, 28, 33, 38, 43, 48, 53, 58, 63, 68, 73, 78, 83, 88, 93, 98)},
		{"two tags", []string{"Genre", "Jazz", "Artist", "Artist 1"}, songs(1, 11, 21, 31, 41, 51, 61, 71, 81, 91)},
		{"empty value matches a missing tag", []string{"Artist", "", "Genre", "Jazz"}, songs(9, 19, 29, 39, 49, 59, 69, 79, 89, 99)},
		{"value needing quotes", []string{"Artist", `Artist "4"`}, nil},
		{"no match", []string{"Genre", "Polka"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmdl := cli.BeginCommandList()
			cmdl.Clear()
			cmdl.FindAdd(tt.args...)
			if err := cmdl.End(); err != nil {
				t.Fatalf("CommandList.End failed: %v", err)
			}
			if got := queueFiles(); !slices.Equal(got, tt.want) {
				t.Errorf("queue = %v, want %v", got, tt.want)
			}
		})
	}

	// Appends to the queue rather than replacing it
	cmdl := cli.BeginCommandList()
	cmdl.Clear()
	cmdl.Add("song0050.ogg")
	cmdl.FindAdd("artist", "Artist 2", "genre", "Rock")
	if err := cmdl.End(); err != nil {
		t.Fatalf("CommandList.End failed: %v", err)
	}
	if got, want := queueFiles(), append(songs(50), songs(2, 12, 22, 32, 42, 52, 62, 72, 82, 92)...); !slices.Equal(got, want) {
		t.Errorf("queue = %v, want %v", got, want)
	}

	// An invalid filter fails the command list
	cmdl = cli.BeginCommandList()
	cmdl.FindAdd("artist")
	if err := cmdl.End(); err == nil {
		t.Error("CommandList.End with an incomplete filter succeeded")
	}
	cmdl = cli.BeginCommandList()
	cmdl.FindAdd("bogus", "x")
	if err := cmdl.End(); err == nil {
		t.Error("CommandList.End with an unknown tag succeeded")
	}
	if cli.Err() != nil {
		t.Errorf("client unusable after an ACK: %v", cli.Err())
	}
}

// songs returns the fake library's file names for the given song indices
func songs(indices ...int) []string {
	var files []string
	for _, i := range indices {
		files = append(files, fmt.Sprintf("song%04d.ogg", i))
	}
	return files
}
