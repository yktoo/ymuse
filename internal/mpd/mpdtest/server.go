// Copyright 2013 The GoMPD Authors. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file

// Package mpdtest implements a fake MPD server for tests.
package mpdtest

import (
	"fmt"
	"io"
	"maps"
	"net"
	"net/textproto"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// MPD's ACK error codes
const (
	accErrorArg        = 2
	accErrorUnknown    = 5
	accErrorNoExist    = 50
	accErrorPlayerSync = 55
	accErrorExist      = 56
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

type server struct {
	mu              sync.Mutex // Serialises command handling across connections
	state           string
	database        []Song               // database of songs
	index           map[string]int       // maps URI to database index
	playlists       map[string]*playlist // Stored playlists by name
	playlistFiles   map[string]*playlist // Playlist files in the music directory by URI
	currentPlaylist *playlist
	pos             int     // in currentPlaylist
	elapsed         float64 // Position in the current song, in seconds
	version         int     // Queue version, incremented on every change, as status reports in "playlist"
	volume          int
	options         map[string]string        // Values of the repeat, random, single and consume options
	started         time.Time                // When the server started, for stats' uptime
	artwork         []byte                   // Picture returned by albumart and readpicture
	onLine          func(line string)        // Called with every request line received
	idleMu          sync.Mutex               // Guards idleClients. Separate from mu, as commands emit changes
	idleClients     map[*idleClient]struct{} // Idle state of every connection
	idlers          atomic.Int32             // Number of connections waiting in idle
	quit            chan struct{}            // Closed once the server is shut down
}

// newServer returns a fresh server state. Its database holds library, or if that's nil, the generated library.
// playlistFiles maps URIs of playlist files to the URIs of their songs
func newServer(library []Song, playlistFiles map[string][]string) *server {
	if library == nil {
		library = generatedLibrary()
	}
	s := &server{
		state:           "stop",
		database:        library,
		index:           make(map[string]int, len(library)),
		playlists:       make(map[string]*playlist),
		playlistFiles:   make(map[string]*playlist, len(playlistFiles)),
		currentPlaylist: newPlaylist(),
		version:         1,
		volume:          100,
		options:         map[string]string{"repeat": "0", "random": "0", "single": "0", "consume": "0"},
		started:         time.Now(),
		artwork:         []byte{0x01, 0x02, 0x03, 0x04, 0x05},
		idleClients:     make(map[*idleClient]struct{}),
		quit:            make(chan struct{}),
	}
	for i, song := range library {
		s.index[song.File] = i
	}
	for uri, files := range playlistFiles {
		pl := newPlaylist()
		for _, file := range files {
			i, ok := s.index[file]
			if !ok {
				panic(fmt.Sprintf("mpdtest: playlist file %q refers to unknown song %q", uri, file))
			}
			pl.Add(i)
		}
		s.playlistFiles[uri] = pl
	}
	return s
}

// findPlaylist returns the stored playlist called name or, if there's none, the playlist file with that URI
func (s *server) findPlaylist(name string) (pl *playlist, ok bool) {
	if pl, ok = s.playlists[name]; !ok {
		pl, ok = s.playlistFiles[name]
	}
	return pl, ok
}

// find returns the database indices of the songs matching the filter in args (see parseFilter), in database order. On
// error, it returns an ACK message
func (s *server) find(args []string, fold bool) (songs []int, errMsg string) {
	f, errMsg := parseFilter(args, fold)
	if errMsg != "" {
		return nil, errMsg
	}
	for i, song := range s.database {
		if f(song) {
			songs = append(songs, i)
		}
	}
	return songs, ""
}

// queueChanged records a change to the queue, as MPD does: it bumps the queue version and notifies idle clients
// directory returns the database indices of the songs directly in the directory uri ("" for the root), sorted by URI,
// and the paths of its subdirectories, sorted. ok is false if there's no such directory
func (s *server) directory(uri string) (songs []int, dirs []string, ok bool) {
	prefix := ""
	if uri != "" {
		prefix = uri + "/"
	}
	seen := map[string]bool{}
	for i, song := range s.database {
		rest, found := strings.CutPrefix(song.File, prefix)
		if !found {
			continue
		}
		ok = true
		if sub, _, isDeeper := strings.Cut(rest, "/"); isDeeper {
			if !seen[sub] {
				seen[sub] = true
				dirs = append(dirs, prefix+sub)
			}
		} else {
			songs = append(songs, i)
		}
	}
	slices.SortFunc(songs, func(a, b int) int { return strings.Compare(s.database[a].File, s.database[b].File) })
	slices.Sort(dirs)
	return songs, dirs, ok || uri == ""
}

func (s *server) queueChanged() {
	s.version++
	s.emit("playlist")
}

// writeQueueSong writes the song at position pos in the queue, with its position and ID
func (s *server) writeQueueSong(p *textproto.Conn, pos int) {
	writeSong(p, s.database[s.currentPlaylist.At(pos)])
	printf(p, "Pos: %d", pos)
	printf(p, "Id: %d", s.currentPlaylist.songs[pos].id)
}

// queuePosOfID returns the queue position of the song whose ID is id, or -1 if there's none
func (s *server) queuePosOfID(id string) int {
	n, err := strconv.Atoi(id)
	if err != nil {
		return -1
	}
	return slices.IndexFunc(s.currentPlaylist.songs, func(e playlistEntry) bool { return e.id == n })
}

// parseRange parses a position (POS) or a range (START:END) in a queue of n songs, as MPD's move and delete accept
func parseRange(arg string, n int) (start, end int, ok bool) {
	from, to, isRange := strings.Cut(arg, ":")
	start, err := strconv.Atoi(from)
	if err != nil {
		return 0, 0, false
	}
	end = start + 1
	if isRange {
		if end, err = strconv.Atoi(to); err != nil {
			return 0, 0, false
		}
	}
	return start, end, start >= 0 && start < end && end <= n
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
	switch args[0] {
	case "close":
		closed = true
		return
	case "list":
		if len(args) < 2 || args[1] == "" {
			ack("too few arguments")
			return
		}
		tag, ok := knownTags[strings.ToLower(args[1])]
		if !ok || tag == "any" {
			ack("Unknown tag type: %s", args[1])
			return
		}
		songs := make([]int, len(s.database))
		for i := range songs {
			songs[i] = i
		}
		if len(args) > 2 {
			var errMsg string
			if songs, errMsg = s.find(args[2:], false); errMsg != "" {
				ack("%s", errMsg)
				return
			}
		}
		if tag == "file" {
			for _, i := range songs {
				printf(p, "file: %s", s.database[i].File)
			}
			break
		}
		// Unique values, sorted, including an empty one for songs without the tag, as MPD does
		var values []string
		for _, i := range songs {
			values = append(values, s.database[i].values(tag)...)
		}
		slices.Sort(values)
		for _, v := range slices.Compact(values) {
			printf(p, "%s: %s", tag, v)
		}
	case "lsinfo":
		// The root, given as "" or no argument, also lists the stored playlists
		uri := ""
		if len(args) > 1 {
			uri = strings.Trim(args[1], "/")
		}
		if i, ok := s.index[uri]; ok {
			writeSong(p, s.database[i])
			break
		}
		songs, dirs, ok := s.directory(uri)
		if !ok {
			ackWithCode(accErrorNoExist, "No such directory")
			return
		}
		for _, i := range songs {
			writeSong(p, s.database[i])
		}
		for _, d := range dirs {
			printf(p, "directory: %s", d)
		}
		for _, file := range slices.Sorted(maps.Keys(s.playlistFiles)) {
			if strings.TrimSuffix(path.Dir(file), ".") == uri {
				printf(p, "playlist: %s", file)
			}
		}
		if uri == "" {
			for _, name := range slices.Sorted(maps.Keys(s.playlists)) {
				printf(p, "playlist: %s", name)
			}
		}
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
			s.writeQueueSong(p, i)
		}
	case "listplaylistinfo":
		if len(args) < 2 {
			ack("too few arguments")
			return
		}
		pl, ok := s.findPlaylist(args[1])
		if !ok {
			ackWithCode(accErrorNoExist, "No such playlist")
			return
		}
		for i := 0; i < pl.Len(); i++ {
			writeSong(p, s.database[pl.At(i)])
		}
	case "playlistadd":
		if len(args) != 3 {
			ack("wrong number of arguments")
			return
		}
		name, uri := args[1], args[2]
		i, ok := s.index[uri]
		if !ok {
			ackWithCode(accErrorNoExist, "No such directory")
			return
		}
		if s.playlists[name] == nil {
			s.playlists[name] = newPlaylist()
		}
		s.playlists[name].Add(i)
		s.emit("stored_playlist")
	case "rm":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		if _, ok := s.playlists[args[1]]; !ok {
			ackWithCode(accErrorNoExist, "No such playlist")
			return
		}
		delete(s.playlists, args[1])
		s.emit("stored_playlist")
	case "rename":
		if len(args) != 3 {
			ack("wrong number of arguments")
			return
		}
		oldVal, newVal := args[1], args[2]
		if _, ok := s.playlists[oldVal]; !ok {
			ackWithCode(accErrorNoExist, "No such playlist")
			return
		}
		if _, ok := s.playlists[newVal]; ok {
			ackWithCode(accErrorExist, "Playlist already exists")
			return
		}
		s.playlists[newVal] = s.playlists[oldVal]
		delete(s.playlists, oldVal)
		s.emit("stored_playlist")
	case "load":
		if len(args) < 2 || len(args) > 3 {
			ack("wrong number of arguments")
			return
		}
		pl, ok := s.findPlaylist(args[1])
		if !ok {
			ackWithCode(accErrorNoExist, "No such playlist")
			return
		}
		start, end := 0, pl.Len()
		if len(args) == 3 {
			if start, end, ok = parseRange(args[2], pl.Len()); !ok {
				ack("Bad song index")
				return
			}
		}
		for i := start; i < end; i++ {
			s.currentPlaylist.Add(pl.At(i))
		}
		s.queueChanged()
	case "save":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		name := args[1]
		if _, ok := s.playlists[name]; ok {
			ackWithCode(accErrorExist, "Playlist already exists")
			return
		}
		s.playlists[name] = newPlaylist()
		s.playlists[name].Append(s.currentPlaylist)
		s.emit("stored_playlist")
	case "clear":
		s.currentPlaylist.Clear()
		s.pos, s.state = 0, "stop"
		s.queueChanged()
	case "find", "search":
		songs, errMsg := s.find(args[1:], args[0] == "search")
		if errMsg != "" {
			ack("%s", errMsg)
			return
		}
		for _, i := range songs {
			writeSong(p, s.database[i])
		}
	case "findadd", "searchadd":
		songs, errMsg := s.find(args[1:], args[0] == "searchadd")
		if errMsg != "" {
			ack("%s", errMsg)
			return
		}
		for _, i := range songs {
			s.currentPlaylist.Add(i)
		}
		s.queueChanged()
	case "add":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		i, ok := s.index[args[1]]
		if !ok {
			ackWithCode(accErrorNoExist, "No such directory")
			return
		}
		s.currentPlaylist.Add(i)
		s.queueChanged()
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
		s.queueChanged()
	case "delete":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		start, end, ok := parseRange(args[1], s.currentPlaylist.Len())
		if !ok {
			ack("Bad song index")
			return
		}
		s.currentPlaylist.songs = slices.Delete(s.currentPlaylist.songs, start, end)
		s.queueChanged()
	case "deleteid":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		pos := s.queuePosOfID(args[1])
		if pos < 0 {
			ackWithCode(accErrorNoExist, "No such song")
			return
		}
		s.currentPlaylist.Delete(pos)
		s.queueChanged()
	case "move":
		if len(args) != 3 {
			ack("wrong number of arguments")
			return
		}
		n := s.currentPlaylist.Len()
		start, end, ok := parseRange(args[1], n)
		to, err := strconv.Atoi(args[2])
		if !ok || err != nil || to < 0 || to+end-start > n {
			ack("Bad song index")
			return
		}
		moved := slices.Clone(s.currentPlaylist.songs[start:end])
		rest := slices.Delete(s.currentPlaylist.songs, start, end)
		s.currentPlaylist.songs = slices.Insert(rest, to, moved...)
		s.queueChanged()
	case "moveid":
		if len(args) != 3 {
			ack("wrong number of arguments")
			return
		}
		from := s.queuePosOfID(args[1])
		if from < 0 {
			ackWithCode(accErrorNoExist, "No such song")
			return
		}
		to, err := strconv.Atoi(args[2])
		if err != nil || to < 0 || to >= s.currentPlaylist.Len() {
			ack("Bad song index")
			return
		}
		entry := s.currentPlaylist.songs[from]
		s.currentPlaylist.songs = slices.Insert(slices.Delete(s.currentPlaylist.songs, from, from+1), to, entry)
		s.queueChanged()
	case "play", "stop":
		if args[0] == "play" && len(args) > 1 {
			pos, err := strconv.Atoi(args[1])
			if err != nil || pos < 0 || pos >= s.currentPlaylist.Len() {
				ack("Bad song index")
				return
			}
			s.pos = pos
		}
		s.emit("player")
		s.state, s.elapsed = args[0], 0
	case "next":
		if s.state == "stop" {
			ackWithCode(accErrorPlayerSync, "Not playing")
			return
		}
		s.emit("player")
		if s.pos < 0 || s.pos >= s.currentPlaylist.Len() {
			s.pos = 0
			break
		}
		s.pos = (s.pos + 1) % s.currentPlaylist.Len()
	case "previous":
		if s.state == "stop" {
			ackWithCode(accErrorPlayerSync, "Not playing")
			return
		}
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
			s.state = "pause"
			if len(args) > 1 && args[1] == "0" {
				s.state = "play"
			}
			s.emit("player")
		}
	case "seekcur":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		t, err := strconv.ParseFloat(args[1], 64)
		if err != nil {
			ack("Number expected")
			return
		}
		if s.state == "stop" {
			ackWithCode(accErrorPlayerSync, "Not playing")
			return
		}
		if strings.HasPrefix(args[1], "+") || strings.HasPrefix(args[1], "-") {
			t += s.elapsed
		}
		s.elapsed = max(t, 0)
		s.emit("player")
	case "setvol":
		if len(args) != 2 {
			ack("wrong number of arguments")
			return
		}
		v, err := strconv.Atoi(args[1])
		if err != nil || v < 0 || v > 100 {
			ack("Number too large: %s", args[1])
			return
		}
		s.volume = v
		s.emit("mixer")
	case "repeat", "random", "single", "consume":
		if len(args) != 2 || (args[1] != "0" && args[1] != "1" && !(args[1] == "oneshot" && args[0] != "random" && args[0] != "repeat")) {
			ack("Boolean (0/1) expected: %s", strings.Join(args[1:], " "))
			return
		}
		s.options[args[0]] = args[1]
		s.emit("options")
	case "status":
		printf(p, "volume: %d", s.volume)
		for _, name := range []string{"repeat", "random", "single", "consume"} {
			printf(p, "%s: %s", name, s.options[name])
		}
		printf(p, "playlist: %d", s.version)
		printf(p, "playlistlength: %d", s.currentPlaylist.Len())
		printf(p, "state: %s", s.state)
		if s.state != "stop" && s.pos < s.currentPlaylist.Len() {
			song := s.database[s.currentPlaylist.At(s.pos)]
			printf(p, "song: %d", s.pos)
			printf(p, "songid: %d", s.currentPlaylist.songs[s.pos].id)
			printf(p, "time: %d:%d", int(s.elapsed), song.Duration)
			printf(p, "elapsed: %.3f", s.elapsed)
			printf(p, "bitrate: 0")
			printf(p, "duration: %d.000", song.Duration)
		}
	case "stats":
		var artists, albums []string
		playtime := 0
		for _, song := range s.database {
			for _, t := range song.Tags {
				switch t.Name {
				case "Artist":
					artists = append(artists, t.Value)
				case "Album":
					albums = append(albums, t.Value)
				}
			}
			playtime += song.Duration
		}
		slices.Sort(artists)
		slices.Sort(albums)
		printf(p, "uptime: %d", int(time.Since(s.started).Seconds()))
		printf(p, "playtime: 0")
		printf(p, "artists: %d", len(slices.Compact(artists)))
		printf(p, "albums: %d", len(slices.Compact(albums)))
		printf(p, "songs: %d", len(s.database))
		printf(p, "db_playtime: %d", playtime)
		printf(p, "db_update: %d", s.started.Unix())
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
	case "currentsong":
		if s.currentPlaylist.Len() == 0 {
			break
		}
		if s.pos >= s.currentPlaylist.Len() {
			s.pos = 0
		}
		s.writeQueueSong(p, s.pos)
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
	s.onLine(line)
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
			s.onLine(line)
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

// Server is a fake MPD server listening on a local TCP port. It emulates a library (see Library) with find, search,
// list and filter expressions, the queue with positions and IDs, stored playlists, status, stats, options, volume,
// outputs and idle events, as checked against a real MPD by the contract tests of package mpd. It logs the requests it
// receives (Commands), and allows to simulate failures: a server that never responds (Silent), a server that stops
// responding (Stall) and a server that dies (Kill). Playback is only a state, so it can't be checked against a real MPD,
// which can't play the contract tests' files: next and previous fail while stopped, as MPD's do, but wrap around the
// queue's ends whatever the repeat option.
type Server struct {
	silent     bool            // Whether to accept connections without ever responding
	password   string          // Password required to run commands, if any
	writeDelay time.Duration   // Delay before each write to a client
	maxConns   int             // Maximum number of open connections, 0 if unlimited
	forbidden  map[string]bool // Commands refused for lack of permission, even after authentication
	library    []Song          // Songs in the database; nil for the generated library

	playlistFiles map[string][]string // Song URIs of the playlist files in the music directory, by the file's URI

	mu      sync.Mutex
	addr    string                // Address the server is listening on
	ln      net.Listener          // Listener, open until Close, so the port stays the server's across Kill and Restart
	srv     *server               // State of the current run; nil when killed or closed
	conns   map[net.Conn]struct{} // Open connections
	stalled chan struct{}         // Closed when the server isn't stalled anymore; nil if not stalled
	accepts int                   // Number of connections accepted, including refused ones
	lines   []string              // Request lines received, across runs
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

// Library replaces the generated library of 100 songs with the given songs, in that order.
func Library(songs ...Song) Option {
	return func(f *Server) { f.library = songs }
}

// PlaylistFile adds a playlist file, such as "rock/mix.m3u", to the music directory, in a directory that also has songs
// or in the root. It holds the library's songs with the given URIs. Unlike a stored playlist, it can't be changed.
func PlaylistFile(uri string, songs ...string) Option {
	return func(f *Server) {
		if f.playlistFiles == nil {
			f.playlistFiles = map[string][]string{}
		}
		f.playlistFiles[uri] = songs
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
	f.srv, f.conns = newServer(f.library, f.playlistFiles), map[net.Conn]struct{}{}
	f.srv.onLine = func(line string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lines = append(f.lines, line)
	}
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

// Commands returns the request lines the server received from all connections so far, in order, exactly as sent:
// commands with their quoted arguments, including command list delimiters, idle and noidle.
func (f *Server) Commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.lines)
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
	printf(p, "OK MPD 0.24.0")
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
