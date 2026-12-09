// Copyright 2013 The GoMPD Authors. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file

// Package mpdtest implements a fake MPD server for tests.
package mpdtest

import (
	"fmt"
	"io"
	"net"
	"net/textproto"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// attrs is a set of attributes returned by MPD.
type attrs map[string]string

// MPD's ACK error codes
const (
	accErrorArg     = 2
	accErrorUnknown = 5
	accErrorNoExist = 50
)

func unquote(line string, start int) (string, int) {
	i := start
	if line[i] != '"' {
		for i < len(line) && (line[i] != ' ' && line[i] != '\t') {
			i++
		}
		return line[start:i], i
	}

	i++ // beginning "
	s := make([]byte, len(line[i:]))
	n := 0
	for i < len(line) {
		if line[i] == '"' { // ending "
			i++
			break
		}
		if line[i] == '\\' && i+1 < len(line) {
			i++
		}
		s[n] = line[i]
		i++
		n++
	}
	return string(s[:n]), i
}

func parseArgs(line string) (args []string) {
	var s string
	i := 0
	for i < len(line) {
		if line[i] == ' ' || line[i] == '\t' {
			i++
			continue
		}
		s, i = unquote(line, i)
		args = append(args, s)
	}
	return
}

type playlistEntry struct {
	song int
	id   int
}

type playlist struct {
	songs []playlistEntry
	maxid int
}

func newPlaylist() *playlist {
	return &playlist{songs: make([]playlistEntry, 0), maxid: 0}
}

func (p *playlist) At(i int) int {
	return p.songs[i].song
}

func (p *playlist) Len() int {
	return len(p.songs)
}

func (p *playlist) Add(song int) int {
	return p.Insert(len(p.songs), song)
}

// Insert inserts song at position pos, which must be within 0..Len(), and returns its ID
func (p *playlist) Insert(pos, song int) int {
	entry := playlistEntry{song: song, id: p.maxid}
	p.songs = slices.Insert(p.songs, pos, entry)
	p.maxid++
	return entry.id
}

func (p *playlist) Delete(i int) {
	if i < 0 || i >= len(p.songs) {
		return
	}
	copy(p.songs[i:], p.songs[i+1:])
	p.songs = p.songs[:len(p.songs)-1]
}

func (p *playlist) Clear() {
	p.songs = p.songs[:0]
}

func (p *playlist) Append(q *playlist) {
	p.songs = slices.Grow(p.songs, q.Len())
	for i := 0; i < q.Len(); i++ {
		p.Add(q.At(i))
	}
}

type sticker struct {
	Name, Value string
}

func newSticker(name, value string) *sticker {
	return &sticker{
		Name:  name,
		Value: value,
	}
}

func (s *sticker) String() string {
	return s.Name + "=" + s.Value
}

type stickers map[string]*sticker

func newStickers() stickers {
	return make(stickers)
}

func (ss stickers) Set(name, value string) {
	if _, ok := ss[name]; !ok {
		ss[name] = newSticker(name, value)
		return
	}
	ss[name].Value = value
}

func (ss stickers) Get(name string) *sticker {
	return ss[name]
}

func (ss stickers) Delete(name string) {
	delete(ss, name)
}

func (ss stickers) Sorted() []*sticker {
	var v []*sticker
	for _, s := range ss {
		v = append(v, s)
	}
	sort.Slice(v, func(i, j int) bool {
		return v[i].Name < v[j].Name
	})
	return v
}

type server struct {
	mu              sync.Mutex // Serialises command handling across connections
	state           string
	database        []attrs        // database of songs
	index           map[string]int // maps URI to database index
	playlists       map[string]*playlist
	currentPlaylist *playlist
	songStickers    map[string]stickers
	pos             int // in currentPlaylist
	artwork         []byte
	idleMu          sync.Mutex               // Guards idleClients. Separate from mu, as commands emit changes
	idleClients     map[*idleClient]struct{} // Idle state of every connection
	idlers          atomic.Int32             // Number of connections waiting in idle
	quit            chan struct{}            // Closed once the server is shut down
}

func newServer() *server {
	s := &server{
		state:           "stop",
		database:        make([]attrs, 100),
		index:           make(map[string]int, 100),
		songStickers:    make(map[string]stickers, 100),
		playlists:       make(map[string]*playlist),
		currentPlaylist: newPlaylist(),
		pos:             0,
		artwork:         []byte{0x01, 0x02, 0x03, 0x04, 0x05},
		idleClients:     make(map[*idleClient]struct{}),
		quit:            make(chan struct{}),
	}
	for i := 0; i < len(s.database); i++ {
		s.database[i] = make(attrs, 5)
		filename := fmt.Sprintf("song%04d.ogg", i)
		s.database[i]["file"] = filename
		s.index[filename] = i
		s.songStickers[filename] = newStickers()
	}
	return s
}

// printf writes a response line to the client. A write error means the client is gone: it's ignored, as the next read
// from the connection fails as well, which ends the session.
func printf(p *textproto.Conn, format string, args ...any) {
	_ = p.PrintfLine(format, args...)
}

func writeBinaryChunk(p *textproto.Conn, data []byte, offset, length int) {
	printf(p, "size: %d", len(data))
	if offset+length > len(data) {
		length = len(data) - offset
	}
	printf(p, "binary: %d", length)
	// Can't use printf() for writing bytes since it'd terminate the data with \r\n instead of just \n. Errors writing
	// to the buffer are sticky, and get handled when the next line is printed
	_, _ = p.W.Write(data[offset : offset+length])
	_ = p.W.WriteByte('\n')
}

// writeResponse runs the command in args and writes its response, terminated with okLine if it succeeds. idx is the
// command's index in a command list, reported in ACK responses (0 outside command lists)
func (s *server) writeResponse(p *textproto.Conn, args []string, okLine string, idx int) (cmdOk, closed bool) {
	if len(args) < 1 {
		printf(p, "ACK [%d@%d] {} No command given", accErrorUnknown, idx)
		return
	}
	ackWithCode := func(code int, format string, a ...any) {
		printf(p, "ACK [%d@%d] {%s} %s", code, idx, args[0], fmt.Sprintf(format, a...))
	}
	ack := func(format string, a ...any) {
		ackWithCode(accErrorArg, format, a...)
	}
cmd:
	switch args[0] {
	case "close":
		closed = true
		return
	case "list":
		if len(args) < 2 || args[1] == "" {
			ack("too few arguments")
			return
		}
		if args[1] == "file" {
			for _, a := range s.database {
				printf(p, "file: %s", a["file"])
			}
		}
	case "listallinfo":
		if len(args) < 2 || args[1] == "" {
			ack("too few arguments")
			return
		}
		// All songs live in one directory, which MPD lists (with its own attributes) before its contents
		printf(p, "directory: music")
		printf(p, "Last-Modified: 2014-07-02T12:32:26Z")
		for _, a := range s.database {
			printf(p, "file: music/%s", a["file"])
			printf(p, "Last-Modified: 2014-07-02T12:32:26Z")
			printf(p, "Title: Jam On It")
		}
	case "lsinfo":
		if len(args) < 2 || args[1] == "" {
			ack("too few arguments")
			return
		}
		for _, a := range s.database {
			printf(p, "file: %s", a["file"])
			printf(p, "Last-Modified: 2014-07-02T12:32:26Z")
			printf(p, "Artist: Newcleus")
			printf(p, "Title: Jam On It")
			printf(p, "Track: 02")
		}
		for _, a := range []string{
			"music/Buck 65 - Dirtbike 1",
			"music/Howlin' Wolf - Moanin' in the Moonlight",
		} {
			printf(p, "directory: %s", a)
		}
		printf(p, "playlist: BBC 6 Music.m3u")
	case "readcomments":
		if len(args) < 2 || args[1] == "" {
			ack("too few arguments")
			return
		}

		printf(p, "TITLE: Jam On It")
		printf(p, "ARTIST: Newcleus")
		printf(p, "ALBUM: Jam on Revenge")
	case "listplaylists":
		for k := range s.playlists {
			printf(p, "playlist: %s", k)
		}
	case "playlistinfo":
		var rng []string
		var start int
		end := s.currentPlaylist.Len()

		if len(args) >= 2 {
			rng = strings.Split(args[1], ":")
		}

		if len(rng) == 1 {
			// Requesting a single song from the playlist at position i.
			i, err := strconv.Atoi(rng[0])
			if err != nil {
				ack("invalid song position")
				return
			}
			start = i
			end = i + 1
		} else if len(rng) == 2 {
			// Requesting a range of the playlist from specified start/end positions.
			var err error
			start, err = strconv.Atoi(rng[0])
			if err != nil {
				ack("integer or range expected")
				return
			}
			end, err = strconv.Atoi(rng[1])
			if err != nil {
				ack("integer or range expected")
				return
			}
			if start < 0 || end < 0 {
				ack("number is negative")
				return
			}
		}

		if start < 0 || start > end || end > s.currentPlaylist.Len() {
			ackWithCode(accErrorArg, "Bad song index")
			return
		}
		for i := start; i < end; i++ {
			printf(p, "file: %s", s.database[s.currentPlaylist.At(i)]["file"])
		}
	case "listplaylistinfo":
		if len(args) < 2 {
			ack("too few arguments")
			return
		}
		pl, ok := s.playlists[args[1]]
		if !ok {
			ack("no such playlist")
			return
		}
		for i := 0; i < pl.Len(); i++ {
			printf(p, "file: %s", s.database[pl.At(i)]["file"])
		}
	case "playlistadd":
		if len(args) != 3 {
			ack("wrong number of arguments")
			return
		}
		name, uri := args[1], args[2]
		i, ok := s.index[uri]
		if !ok {
			ack("URI not found")
			return
		}
		if s.playlists[name] == nil {
			s.playlists[name] = newPlaylist()
		}
		s.playlists[name].Add(i)
	case "playlistdelete":
		if len(args) != 3 {
			ack("wrong number of arguments")
			return
		}
		name := args[1]
		pos, err := strconv.Atoi(args[2])
		if err != nil {
			ack("invalid position number")
			return
		}
		pl, ok := s.playlists[name]
		if !ok {
			ack("playlist not found")
			return
		}
		if pos < 0 || pos >= pl.Len() {
			ack("invalid song position")
			return
		}
		pl.Delete(pos)
	case "playlistclear":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		pl, ok := s.playlists[args[1]]
		if !ok {
			ack("playlist not found")
			return
		}
		pl.Clear()
	case "rm":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		_, ok := s.playlists[args[1]]
		if !ok {
			ack("playlist not found")
			return
		}
		delete(s.playlists, args[1])
	case "rename":
		if len(args) != 3 {
			ack("wrong number of arguments")
			return
		}
		oldVal, newVal := args[1], args[2]
		_, ok := s.playlists[oldVal]
		if !ok {
			ack("playlist %s does not exist", oldVal)
			return
		}
		_, ok = s.playlists[newVal]
		if ok {
			ack("playlist %s already exists", newVal)
			return
		}
		s.playlists[newVal] = s.playlists[oldVal]
		delete(s.playlists, oldVal)
	case "load":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		pl, ok := s.playlists[args[1]]
		if !ok {
			ack("playlist %s does not exist", args[1])
			return
		}
		s.currentPlaylist.Append(pl)
	case "clear":
		s.currentPlaylist.Clear()
	case "add":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		i, ok := s.index[args[1]]
		if !ok {
			ack("URI not found")
			return
		}
		s.currentPlaylist.Add(i)
	case "addid":
		if len(args) < 2 || len(args) > 3 {
			ack("wrong number of arguments")
			return
		}
		// Malformed responses, which the client must reject while staying in sync
		switch args[1] {
		case "song-with-bad-id":
			printf(p, "Id: x")
			break cmd
		case "song-without-id":
			break cmd
		}
		i, ok := s.index[args[1]]
		if !ok {
			ackWithCode(accErrorNoExist, "No such song")
			return
		}
		pos := s.currentPlaylist.Len()
		if len(args) == 3 {
			var err error
			if pos, err = strconv.Atoi(args[2]); err != nil || pos < 0 || pos > s.currentPlaylist.Len() {
				ackWithCode(accErrorArg, "Bad song index")
				return
			}
		}
		id := s.currentPlaylist.Insert(pos, i)
		printf(p, "Id: %d", id)
	case "prio":
		if len(args) != 3 {
			ack("wrong number of arguments")
			return
		}
		rng := strings.Split(args[2], ":")
		prio, err := strconv.Atoi(args[1])
		if err != nil || prio < 0 || prio > 255 {
			ack("invalid priority")
			return
		}

		switch len(rng) {
		case 1:
			// Updating a single song from the playlist at position i.
			i, err := strconv.Atoi(rng[0])
			if err != nil {
				ack("invalid song position")
				return
			}
			// Note: we don't check end as it does not matter for our test case
			if i < 0 {
				ack("invalid song position")
				return
			}
		case 2:
			// Updating a range of the playlist from specified start/end positions.
			start, err := strconv.Atoi(rng[0])
			if err != nil {
				ack("integer or range expected")
				return
			}
			end, err := strconv.Atoi(rng[1])
			if err != nil {
				ack("integer or range expected")
				return
			}
			if start < 0 || end < 0 {
				ack("number is negative")
				return
			}
		default:
			ack("invalid range")
			return
		}
	case "shuffle":
		// Takes an optional position or range. Reverses the songs instead, so the order is predictable
		start, end := 0, s.currentPlaylist.Len()
		if len(args) > 2 {
			ack("wrong number of arguments")
			return
		}
		if len(args) == 2 {
			from, to, isRange := strings.Cut(args[1], ":")
			var err1, err2 error
			start, err1 = strconv.Atoi(from)
			end, err2 = start+1, nil
			if isRange {
				end, err2 = strconv.Atoi(to)
			}
			if err1 != nil || err2 != nil || start < 0 || end < start || end > s.currentPlaylist.Len() {
				ackWithCode(accErrorArg, "Bad song index")
				return
			}
		}
		slices.Reverse(s.currentPlaylist.songs[start:end])
		s.emit("playlist")
	case "prioid":
		if len(args) != 3 {
			ack("wrong number of arguments")
			return
		}
		prio, err := strconv.Atoi(args[1])
		if err != nil || prio < 0 || prio > 255 {
			ack("invalid priority")
			return
		}
		id, err := strconv.Atoi(args[2])
		if err != nil || id < 0 {
			ack("invalid song ID")
			return
		}
	case "delete":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		i, err := strconv.Atoi(args[1])
		if err != nil {
			ack("invalid song position")
			return
		}
		s.emit("playlist")
		if i < 0 || i >= s.currentPlaylist.Len() {
			ack("invalid song position")
			return
		}
		s.currentPlaylist.Delete(i)
	case "deleteid":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		id, err := strconv.Atoi(args[1])
		if err != nil {
			ack("invalid song ID")
			return
		}
		s.emit("playlist")
		deleted := false
		for i, song := range s.currentPlaylist.songs {
			if song.id == id {
				deleted = true
				s.currentPlaylist.Delete(i)
				break
			}
		}
		if !deleted {
			ackWithCode(accErrorNoExist, "No such song")
			return
		}
	case "save":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		name := args[1]
		_, ok := s.playlists[name]
		if ok {
			ack("playlist %s already exists", name)
			return
		}
		s.playlists[name] = newPlaylist()
		s.playlists[name].Append(s.currentPlaylist)
	case "play", "stop":
		s.emit("player")
		s.state = args[0]
	case "next":
		s.emit("player")
		if s.pos < 0 || s.pos >= s.currentPlaylist.Len() {
			s.pos = 0
			break
		}
		s.pos = (s.pos + 1) % s.currentPlaylist.Len()
	case "previous":
		s.emit("player")
		if s.pos < 0 || s.pos >= s.currentPlaylist.Len() {
			s.pos = 0
			break
		}
		if s.pos == 0 {
			s.pos = s.currentPlaylist.Len() - 1
			break
		}
		s.pos--
	case "pause":
		if s.state != "stop" {
			s.state = args[0]
		}
	case "status":
		state := s.state
		printf(p, "state: %s", state)
	case "update", "rescan":
		if len(args) < 2 || args[1] == "" {
			ack("too few arguments")
			return
		}
		switch args[1] {
		case "bad-job-id": // Malformed responses, as above
			printf(p, "updating_db: x")
		case "no-job-id":
		default:
			printf(p, "updating_db: 1")
		}
	case "ping":
	case "currentsong":
		if s.currentPlaylist.Len() == 0 {
			break
		}
		if s.pos >= s.currentPlaylist.Len() {
			s.pos = 0
		}
		printf(p, "file: %s", s.database[s.currentPlaylist.At(s.pos)]["file"])
	case "albumart":
		if len(args) < 2 || len(args) > 3 {
			ack("wrong number of arguments")
			return
		}
		artLen, offset := len(s.artwork), 0
		var err error
		if len(args) == 3 {
			if offset, err = strconv.Atoi(args[2]); err != nil {
				ack("invalid offset value: %v", err)
				return
			} else if offset >= artLen {
				ack("offset beyond end of file")
				return
			}
		}

		switch args[1] {
		case "/file/with/small-artwork":
			// Give away the entire "file" at once
			writeBinaryChunk(p, s.artwork, offset, len(s.artwork))
		case "/file/with/huge-artwork":
			// Give away the "file" 3 bytes at a time
			writeBinaryChunk(p, s.artwork, offset, 3)
		default:
			ack("no artwork found")
			return
		}

	case "readpicture":
		if len(args) < 2 || len(args) > 3 {
			ack("wrong number of arguments")
			return
		}
		artLen, offset := len(s.artwork), 0
		var err error
		if len(args) == 3 {
			if offset, err = strconv.Atoi(args[2]); err != nil {
				ack("invalid offset value: %v", err)
				return
			} else if offset >= artLen {
				ack("offset beyond end of file")
				return
			}
		}

		switch args[1] {
		case "/file/with/small-artwork":
			// Give away the entire "file" at once
			writeBinaryChunk(p, s.artwork, offset, len(s.artwork))
		case "/file/with/huge-artwork":
			// Give away the "file" 3 bytes at a time
			writeBinaryChunk(p, s.artwork, offset, 3)
		case "/file/without-picture":
			// MPD responds with a bare OK if there's no picture
		case "/file/with/negative-length":
			// Malformed responses, which the client must reject without reading any further
			printf(p, "size: 5")
			printf(p, "binary: -1")
		case "/file/with/huge-length":
			printf(p, "size: 5")
			printf(p, "binary: 9223372036854775807")
		case "/file/with/negative-size":
			printf(p, "size: -5")
			printf(p, "binary: 5")
		default:
			ack("no artwork found")
			return
		}

	case "outputs":
		printf(p, "outputid: 0")
		printf(p, "outputenabled: 1")
		printf(p, "outputname: downstairs")
		printf(p, "outputid: 1")
		printf(p, "outputenabled: 0")
		printf(p, "outputname: upstairs")
	case "disableoutput", "enableoutput":
	case "sticker":
		if len(args) < 4 {
			ack("too few arguments")
			return
		}
		if args[2] != "song" {
			ack("Invalid object type %q", args[2])
			return
		}
		uri := args[3]

		switch args[1] {
		case "get":
			if len(args) < 5 {
				ack("bad request")
				return
			}
			name := args[4]
			v, ok := s.songStickers[uri]
			if !ok {
				ack("No such song %q", uri)
				return
			}
			stk := v.Get(name)
			if stk == nil {
				ack("no such sticker %q", name)
				return
			}
			printf(p, "sticker: %s", stk)

		case "set":
			if len(args) < 6 {
				ack("bad request")
				return
			}
			v, ok := s.songStickers[uri]
			if !ok {
				ack("No such song %q", uri)
				return
			}
			v.Set(args[4], args[5])

		case "delete":
			if len(args) < 5 {
				ack("bad request")
				return
			}
			name := args[4]
			v, ok := s.songStickers[uri]
			if !ok {
				ack("No such song %q", uri)
				return
			}
			if stk := v.Get(name); stk == nil {
				ack("No such sticker %q", name)
				return
			}
			v.Delete(name)

		case "list":
			v, ok := s.songStickers[uri]
			if !ok {
				ack("No such song %q", uri)
				return
			}
			for _, stk := range v.Sorted() {
				printf(p, "sticker: %s", stk)
			}

		case "find":
			if len(args) < 5 {
				ack("bad request")
				return
			}
			name := args[4]

			for file, v := range s.songStickers {
				if stk := v.Get(name); stk != nil {
					printf(p, "file: %s", file)
					printf(p, "sticker: %s", stk)
				}
			}
		}
	default:
		printf(p, "ACK [%d@%d] {} unknown command %q", accErrorUnknown, idx, args[0])
		return
	}
	cmdOk = true
	printf(p, "%s", okLine)
	return
}

type requestType int

const (
	simple requestType = iota
	commandListOk
	idle
	noIdle
)

type request struct {
	typ     requestType
	args    []string
	cmdList [][]string
}

func (s *server) readRequest(p *textproto.Conn) (*request, error) {
	line, err := p.ReadLine()
	if err != nil {
		return nil, err
	}
	args := parseArgs(line)
	if len(args) == 0 {
		return &request{typ: simple, args: args}, nil
	}
	switch args[0] {
	case "command_list_ok_begin":
		var cmdList [][]string
		for {
			line, err := p.ReadLine()
			if err != nil {
				return nil, err
			}
			args = parseArgs(line)
			if len(args) > 0 && args[0] == "command_list_end" {
				break
			}
			cmdList = append(cmdList, args)
		}
		return &request{typ: commandListOk, cmdList: cmdList}, nil

	case "idle":
		return &request{typ: idle, args: args}, nil

	case "noidle":
		return &request{typ: noIdle, args: args}, nil
	}
	return &request{typ: simple, args: args}, nil
}

// idleClient is the idle state of a connection. Like MPD, it collects the subsystems changed since its last idle
// response, so that changes made while the client isn't idling get reported by its next idle
type idleClient struct {
	mu      sync.Mutex
	pending map[string]bool // Subsystems changed since the last idle response
	changed chan struct{}   // Signalled when pending gets a new subsystem
}

// take returns the pending subsystems among subsystems, in that order. If there are any, it clears all pending
// subsystems, including those not asked for, as MPD does
func (c *idleClient) take(subsystems []string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var names []string
	for _, name := range subsystems {
		if c.pending[name] {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		clear(c.pending)
	}
	return names
}

// addIdleClient registers the idle state of a new connection
func (s *server) addIdleClient() *idleClient {
	c := &idleClient{pending: map[string]bool{}, changed: make(chan struct{}, 1)}
	s.idleMu.Lock()
	defer s.idleMu.Unlock()
	s.idleClients[c] = struct{}{}
	return c
}

// removeIdleClient unregisters the idle state of a closed connection
func (s *server) removeIdleClient(c *idleClient) {
	s.idleMu.Lock()
	defer s.idleMu.Unlock()
	delete(s.idleClients, c)
}

// emit reports a change in the subsystem name to all connections. It never blocks
func (s *server) emit(name string) {
	s.idleMu.Lock()
	defer s.idleMu.Unlock()
	for c := range s.idleClients {
		c.mu.Lock()
		c.pending[name] = true
		c.mu.Unlock()
		select {
		case c.changed <- struct{}{}:
		default:
		}
	}
}

// writeIdleResponse waits for a change in subsystems (all if empty), or for the end of idle, signalled via endIdle.
// All changes pending by then are reported in one response. connDone is closed once the client's connection is gone
func (s *server) writeIdleResponse(
	p *textproto.Conn, id uint, client *idleClient, endIdle, connDone chan struct{}, subsystems []string,
) {
	p.StartResponse(id)
	defer p.EndResponse(id)
	if len(subsystems) == 0 {
		subsystems = knownSubsystems
	}

	// Wait for changes, unless there are some already
	names := client.take(subsystems)
	if len(names) == 0 {
		s.idlers.Add(1)
		for len(names) == 0 {
			select {
			case <-client.changed:
				names = client.take(subsystems)
			case <-endIdle:
				s.idlers.Add(-1)
				printf(p, "OK")
				return
			case <-connDone:
				s.idlers.Add(-1)
				return
			case <-s.quit:
				s.idlers.Add(-1)
				return
			}
		}
		s.idlers.Add(-1)
	}

	for _, name := range names {
		printf(p, "changed: %s", name)
	}
	printf(p, "OK")

	// Wait for the next request, which ends idle
	select {
	case <-endIdle:
	case <-connDone:
	case <-s.quit:
	}
}

var knownSubsystems = []string{
	"database",
	"update",
	"stored_playlist",
	"playlist",
	"player",
	"mixer",
	"output",
	"options",
}

// Server is a fake MPD server listening on a local TCP port. It emulates a small library, the queue, playlists,
// stickers, outputs and idle, and allows to simulate failures: a server that never responds (Silent), a server that
// stops responding (Stall) and a server that dies (Kill).
type Server struct {
	silent     bool            // Whether to accept connections without ever responding
	password   string          // Password required to run commands, if any
	writeDelay time.Duration   // Delay before each write to a client
	maxConns   int             // Maximum number of open connections, 0 if unlimited
	forbidden  map[string]bool // Commands refused for lack of permission, even after authentication

	mu      sync.Mutex
	addr    string                // Address the server is listening on
	ln      net.Listener          // Listener, open until Close, so the port stays the server's across Kill and Restart
	srv     *server               // State of the current run; nil when killed or closed
	conns   map[net.Conn]struct{} // Open connections
	stalled chan struct{}         // Closed when the server isn't stalled anymore; nil if not stalled
	accepts int                   // Number of connections accepted, including refused ones
}

// Option configures a Server.
type Option func(*Server)

// Silent makes the server accept connections without ever sending anything.
func Silent() Option {
	return func(f *Server) { f.silent = true }
}

// Password makes the server require authentication with password before running commands.
func Password(password string) Option {
	return func(f *Server) { f.password = password }
}

// MaxConnections makes the server close any connection beyond n open ones right away, without a greeting, as MPD does
// once max_connections is reached.
func MaxConnections(n int) Option {
	return func(f *Server) { f.maxConns = n }
}

// Forbid makes the server refuse the given commands for lack of permission, as MPD does when its permissions for the
// client don't include them.
func Forbid(commands ...string) Option {
	return func(f *Server) {
		if f.forbidden == nil {
			f.forbidden = map[string]bool{}
		}
		for _, cmd := range commands {
			f.forbidden[cmd] = true
		}
	}
}

// WriteDelay makes the server pause for d before every write to a client, which normally happens once per response
// line. It simulates a slow server or network.
func WriteDelay(d time.Duration) Option {
	return func(f *Server) { f.writeDelay = d }
}

// slowConn is a net.Conn that delays every write
type slowConn struct {
	net.Conn
	delay time.Duration
}

func (c slowConn) Write(b []byte) (int, error) {
	time.Sleep(c.delay)
	return c.Conn.Write(b)
}

// New starts a fake MPD server on a random local TCP port. The server is killed when the test finishes.
func New(t testing.TB, opts ...Option) *Server {
	t.Helper()
	f, err := Start(opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

// Start starts a fake MPD server on a random local TCP port. The caller must Close it when done.
func Start(opts ...Option) (*Server, error) {
	f := &Server{}
	for _, opt := range opts {
		opt(f)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("mpdtest: listen failed: %w", err)
	}
	f.addr, f.ln = ln.Addr().String(), ln
	f.run()
	go f.accept(ln)
	return f, nil
}

// Network returns the server's network, which is always "tcp".
func (f *Server) Network() string {
	return "tcp"
}

// Addr returns the address the server is listening on.
func (f *Server) Addr() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addr
}

// run starts a new run of the server, with a fresh state
func (f *Server) run() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.srv, f.conns = newServer(), map[net.Conn]struct{}{}
}

func (f *Server) accept(ln net.Listener) {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		s := f.srv
		if s == nil {
			// Killed: drop the connection
			f.mu.Unlock()
			_ = conn.Close()
			continue
		}
		f.accepts++
		if f.maxConns > 0 && len(f.conns) >= f.maxConns {
			// Too many connections
			f.mu.Unlock()
			_ = conn.Close()
			continue
		}
		f.conns[conn] = struct{}{}
		f.mu.Unlock()
		if !f.silent {
			go f.handleConnection(s, conn)
		}
	}
}

// Kill simulates MPD dying: the server drops all connections, and its state gets lost. Until Restart, it closes new
// connections right away, so clients get EOF instead of a refused connection. Keeping the port open means no other
// process can take it meanwhile.
func (f *Server) Kill() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.srv == nil {
		return
	}
	close(f.srv.quit)
	for conn := range f.conns {
		_ = conn.Close()
	}
	f.srv, f.conns = nil, nil
}

// Restart brings a killed server back on the same address, with a fresh state.
func (f *Server) Restart(t testing.TB) {
	t.Helper()
	f.mu.Lock()
	alive, closed := f.srv != nil, f.ln == nil
	f.mu.Unlock()
	switch {
	case closed:
		t.Fatal("mpdtest: Restart after Close")
	case alive:
		t.Fatal("mpdtest: Restart without Kill")
	}
	f.run()
}

// Close kills the server and stops listening.
func (f *Server) Close() {
	f.Kill()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ln != nil {
		_ = f.ln.Close()
		f.ln = nil
	}
}

// Accepts returns the number of connections the server has accepted, including those it closed right away for
// exceeding MaxConnections.
func (f *Server) Accepts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.accepts
}

// IdleCount returns the number of connections waiting in idle.
func (f *Server) IdleCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.srv == nil {
		return 0
	}
	return int(f.srv.idlers.Load())
}

// Notify reports a change in the given subsystem to idling clients.
func (f *Server) Notify(subsystem string) {
	f.mu.Lock()
	s := f.srv
	f.mu.Unlock()
	if s != nil {
		s.emit(subsystem)
	}
}

// Stall makes the server stop responding to requests (but keep reading them) until Unstall is called.
func (f *Server) Stall() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stalled == nil {
		f.stalled = make(chan struct{})
	}
}

// Unstall makes a stalled server respond again, including to requests received while stalled.
func (f *Server) Unstall() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stalled != nil {
		close(f.stalled)
		f.stalled = nil
	}
}

// waitUnstalled blocks while the server is stalled. Returns false if the server or the connection is gone meanwhile
func (f *Server) waitUnstalled(s *server, connDone chan struct{}) bool {
	f.mu.Lock()
	stalled := f.stalled
	f.mu.Unlock()
	if stalled == nil {
		return true
	}
	select {
	case <-stalled:
		return true
	case <-connDone:
	case <-s.quit:
	}
	return false
}

func (f *Server) handleConnection(s *server, conn net.Conn) {
	var rwc io.ReadWriteCloser = conn
	if f.writeDelay > 0 {
		rwc = slowConn{conn, f.writeDelay}
	}
	p := textproto.NewConn(rwc)
	connDone := make(chan struct{})
	defer func() {
		close(connDone)
		_ = p.Close()
		f.mu.Lock()
		delete(f.conns, conn)
		f.mu.Unlock()
	}()

	// Collect changes from the start: the client may expect them once it's got the greeting
	idleClient := s.addIdleClient()
	defer s.removeIdleClient(idleClient)

	id := p.Next()
	p.StartRequest(id)
	p.EndRequest(id)
	p.StartResponse(id)
	printf(p, "OK MPD 0.23.0")
	p.EndResponse(id)

	authenticated := f.password == ""
	endIdle := make(chan struct{})
	inIdle := false
	for {
		id := p.Next()
		p.StartRequest(id)
		req, err := s.readRequest(p)
		if err != nil {
			return
		}
		// We need to do this inside request because idle response
		// may not have ended yet, but it will end after the following.
		if inIdle {
			select {
			case endIdle <- struct{}{}:
			case <-s.quit:
				return
			}
			inIdle = false
		}
		p.EndRequest(id)

		if !f.waitUnstalled(s, connDone) {
			return
		}

		// Check permissions
		cmdName := ""
		if len(req.args) > 0 {
			cmdName = req.args[0]
		} else if len(req.cmdList) > 0 && len(req.cmdList[0]) > 0 {
			cmdName = req.cmdList[0][0]
		}
		if req.typ == simple && cmdName == "password" {
			p.StartResponse(id)
			if len(req.args) == 2 && req.args[1] == f.password {
				authenticated = true
				printf(p, "OK")
			} else {
				printf(p, "ACK [3@0] {password} incorrect password")
			}
			p.EndResponse(id)
			continue
		}
		if (!authenticated || f.forbidden[cmdName]) && req.typ != noIdle && cmdName != "close" {
			p.StartResponse(id)
			printf(p, "ACK [4@0] {%s} you don't have permission for \"%s\"", cmdName, cmdName)
			p.EndResponse(id)
			continue
		}

		if req.typ == idle {
			inIdle = true
			go s.writeIdleResponse(p, id, idleClient, endIdle, connDone, req.args[1:])
			// writeIdleResponse does it's own StartResponse/EndResponse
			continue
		}

		p.StartResponse(id)
		s.mu.Lock()
		closed := false
		//goland:noinspection GoSwitchMissingCasesForIotaConsts
		switch req.typ {
		case noIdle:
		case commandListOk:
			ok := true
			for i, args := range req.cmdList {
				ok, closed = s.writeResponse(p, args, "list_OK", i)
				if closed || !ok {
					break
				}
			}
			if ok && !closed {
				printf(p, "OK")
			}
		case simple:
			_, closed = s.writeResponse(p, req.args, "OK", 0)
		}
		s.mu.Unlock()
		p.EndResponse(id)
		if closed {
			return
		}
	}
}
