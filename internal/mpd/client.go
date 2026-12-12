// Copyright 2009 The GoMPD Authors. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpd

import (
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Quote quotes string VALUES in the format understood by MPD.
// See: https://github.com/MusicPlayerDaemon/MPD/blob/master/src/util/Tokenizer.cxx
// NB: this function shouldn't be used on the PROTOCOL LEVEL because it considers single quotes special chars and
// escapes them.
func quote(s string) string {
	// strings.Builder makes a single allocation here, as its String() doesn't copy the buffer
	var q strings.Builder
	q.Grow(2 + 2*len(s))
	q.WriteByte('"')
	for _, c := range []byte(s) {
		// We need to escape single/double quotes and a backslash by prepending them with a '\'
		switch c {
		case '"', '\\', '\'':
			q.WriteByte('\\')
		}
		q.WriteByte(c)
	}
	q.WriteByte('"')
	return q.String()
}

// Quote quotes each string of args in the format understood by MPD.
// See: https://github.com/MusicPlayerDaemon/MPD/blob/master/src/util/Tokenizer.cxx
func quoteArgs(args []string) string {
	quoted := make([]string, len(args))
	for index, arg := range args {
		quoted[index] = quote(arg)
	}
	return strings.Join(quoted, " ")
}

// ErrClosed is returned by requests on a Client that has been closed.
var ErrClosed = errors.New("mpd: connection closed")

// Client represents a client connection to a MPD server. Create it with Dialer.Dial.
type Client struct {
	conn    *timeoutConn
	text    *textproto.Conn
	version string

	// writeMu is held while sending a request. A command list holds it from its first to its last command, so that
	// requests made concurrently (for example, by different goroutines) don't end up inside the list
	writeMu sync.Mutex

	mu  sync.Mutex // Guards err
	err error      // The error that made the connection unusable, if any
}

// Error represents an error returned by the MPD server.
// It contains the error number, the index of the causing command in the command list,
// the name of the command in the command list and the error message.
type Error struct {
	Code             ErrorCode
	CommandListIndex int
	CommandName      string
	Message          string
}

// ErrorCode is the error code of a Error.
type ErrorCode int

// ErrorCodes as defined in MPD source (https://www.musicpd.org/doc/api/html/Ack_8hxx_source.html)
// version 0.21.
//
//goland:noinspection GoUnusedConst
const (
	ErrorNotList       ErrorCode = 1
	ErrorArg           ErrorCode = 2
	ErrorPassword      ErrorCode = 3
	ErrorPermission    ErrorCode = 4
	ErrorUnknown       ErrorCode = 5
	ErrorNoExist       ErrorCode = 50
	ErrorPlaylistMax   ErrorCode = 51
	ErrorSystem        ErrorCode = 52
	ErrorPlaylistLoad  ErrorCode = 53
	ErrorUpdateAlready ErrorCode = 54
	ErrorPlayerSync    ErrorCode = 55
	ErrorExist         ErrorCode = 56
)

func (e Error) Error() string {
	if e.CommandName != "" {
		return fmt.Sprintf("command '%s' failed: %s", e.CommandName, e.Message)
	}
	return e.Message
}

// Attrs is a set of attributes returned by MPD. A tag MPD sends several times, one line per value (e.g. two Artist
// lines for a duet), holds all the distinct values in order, joined with "; ".
type Attrs map[string]string

// attrValueSeparator separates the values of a key MPD sends several times
const attrValueSeparator = "; "

// add sets the key to the value, or appends the value to the key's existing one, unless that already includes it: MPD
// can send the same value more than once, presumably when a file has it in several kinds of tags (e.g. ID3 and APE).
func (a Attrs) add(key, value string) {
	if old, ok := a[key]; ok {
		// Compare whole values: "1" isn't included in "10; 11"
		const sep = attrValueSeparator
		if strings.Contains(sep+old+sep, sep+value+sep) {
			return
		}
		value = old + attrValueSeparator + value
	}
	a[key] = value
}

// Version returns the protocol version used as provided during the handshake.
func (c *Client) Version() string {
	return c.version
}

// Err returns the error that made the connection unusable, or nil if it's still healthy. It's the way to tell whether
// a request's error has broken the connection: I/O errors and protocol errors (textproto.ProtocolError), which mean
// the client has lost track of the responses, always do. MPD errors (Error) and responses that were read in full but
// whose content is unexpected never do
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// fail marks the connection unusable because of err and closes it: after an I/O or protocol error the client can't
// tell where the next response begins. Returns the first such error, which all subsequent requests return too: a
// request queued behind the failed one would otherwise report the closed connection instead of the actual cause.
func (c *Client) fail(err error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = err
		_ = c.conn.Close()
	}
	return c.err
}

// protocolError fails the connection with a protocol error built from msg.
func (c *Client) protocolError(msg string) error {
	return c.fail(textproto.ProtocolError(msg))
}

// responseError returns an error about a response that was read in full, but whose content isn't as expected. Unlike a
// protocol error, it leaves the connection usable, as the next response is where it's supposed to be.
func responseError(format string, a ...any) error {
	return fmt.Errorf("unexpected MPD response: "+format, a...)
}

// We are reimplemeting Cmd() and PrintfLine() from textproto here, because
// the original functions append CR-LF to the end of commands. This behavior
// violates the MPD protocol: Commands must be terminated by '\n'.
func (c *Client) cmd(format string, args ...any) (uint, error) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.cmdLocked(format, args...)
}

// cmdLocked sends a command like cmd, with writeMu already held.
func (c *Client) cmdLocked(format string, args ...any) (uint, error) {
	if err := c.Err(); err != nil {
		return 0, err
	}
	id := c.text.Next()
	c.text.StartRequest(id)
	err := c.printfLine(format, args...)
	c.text.EndRequest(id)
	if err != nil {
		// Nobody is going to read the response: skip it, otherwise concurrent requests waiting for their turn in the
		// pipeline would block forever
		c.text.StartResponse(id)
		c.text.EndResponse(id)
		return 0, err
	}
	return id, nil
}

func (c *Client) printfLine(format string, args ...any) error {
	// Errors writing to the buffer are sticky and returned by Flush()
	_, _ = fmt.Fprintf(c.text.W, format, args...)
	_ = c.text.W.WriteByte('\n')
	if err := c.text.W.Flush(); err != nil {
		return c.fail(err)
	}
	return nil
}

// Close terminates the connection with MPD. It's safe to call more than once.
func (c *Client) Close() error {
	// Politely say goodbye, unless another request is being sent (possibly a command list), which mustn't be mixed with
	// this. The write is bounded by the write timeout, if any
	if c.writeMu.TryLock() {
		if c.Err() == nil {
			_ = c.printfLine("close")
		}
		c.writeMu.Unlock()
	}
	return c.closeConn()
}

// Abort closes the network connection right away, without telling MPD. Unlike other methods, it's safe to call while
// another goroutine is waiting for MPD: the pending request fails. All subsequent requests fail with ErrClosed.
func (c *Client) Abort() error {
	return c.closeConn()
}

// closeConn closes the network connection, unless it's already closed, and makes all subsequent requests fail with
// ErrClosed.
func (c *Client) closeConn() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		// Already closed, possibly on failure: keep reporting the original error
		return nil
	}
	c.err = ErrClosed
	return c.conn.Close()
}

func (c *Client) readList(key string) (list []string, err error) {
	list = []string{}
	key += ": "
	for {
		line, err := c.readLine()
		if err != nil {
			return nil, err
		}
		if line == "OK" {
			break
		}
		if !strings.HasPrefix(line, key) {
			return nil, c.protocolError("unexpected: " + line)
		}
		list = append(list, line[len(key):])
	}
	return
}

func (c *Client) readLine() (string, error) {
	line, err := c.text.ReadLine()
	if err != nil {
		return "", c.fail(err)
	}
	if strings.HasPrefix(line, "ACK ") {
		cur := line[4:]
		var code, idx int
		if strings.HasPrefix(cur, "[") {
			sep := strings.Index(cur, "@")
			end := strings.Index(cur, "] ")
			if sep > 0 && end > 0 {
				code, err = strconv.Atoi(cur[1:sep])
				if err != nil {
					return "", c.fail(err)
				}
				idx, err = strconv.Atoi(cur[sep+1 : end])
				if err != nil {
					return "", c.fail(err)
				}
				cur = cur[end+2:]
			}
		}
		var cmd string
		if strings.HasPrefix(cur, "{") {
			if end := strings.Index(cur, "} "); end > 0 {
				cmd = cur[1:end]
				cur = cur[end+2:]
			}
		}
		msg := strings.TrimSpace(cur)
		return "", Error{
			Code:             ErrorCode(code),
			CommandListIndex: idx,
			CommandName:      cmd,
			Message:          msg,
		}
	}
	return line, nil
}

func (c *Client) readBytes(length int) ([]byte, error) {
	// Read the entire chunk of data. ReadFull() makes sure the data length matches the expectation
	data := make([]byte, length)
	if _, err := io.ReadFull(c.text.R, data); err != nil {
		return nil, c.fail(err)
	}

	// Verify there's a linebreak afterwards and skip it
	termByte, err := c.text.R.ReadByte()
	if err != nil {
		return nil, c.protocolError("failed to read binary data terminator: " + err.Error())
	}
	if termByte != '\n' {
		return nil, c.protocolError(fmt.Sprintf("wrong binary data terminator: want 0x0a, got %x", termByte))
	}
	return data, nil
}

func (c *Client) readAttrsList(startKey string) (attrs []Attrs, err error) {
	attrs = []Attrs{}
	startKey += ": "
	for {
		line, err := c.readLine()
		if err != nil {
			return nil, err
		}
		if line == "OK" {
			break
		}
		if strings.HasPrefix(line, startKey) { // new entry begins
			attrs = append(attrs, Attrs{})
		}
		if len(attrs) == 0 {
			return nil, c.protocolError("unexpected: " + line)
		}
		before, after, ok := strings.Cut(line, ": ")
		if !ok {
			return nil, c.protocolError("can't parse line: " + line)
		}
		attrs[len(attrs)-1].add(before, after)
	}
	return attrs, nil
}

func (c *Client) readAttrs(terminator string) (attrs Attrs, err error) {
	attrs = make(Attrs)
	for {
		line, err := c.readLine()
		if err != nil {
			return nil, err
		}
		if line == terminator {
			break
		}
		before, after, ok := strings.Cut(line, ": ")
		if !ok {
			return nil, c.protocolError("can't parse line: " + line)
		}
		attrs.add(before, after)
	}
	return
}

// maxBinarySize is the largest binary response (and size of the whole binary object) accepted from MPD. It guards
// against allocating an absurd amount of memory because of a corrupted or malicious response; real pictures are much
// smaller.
const maxBinarySize = 64 << 20

// parseBinarySize parses the value of a binary response's size or length attribute named key.
func (c *Client) parseBinarySize(key, value string) (int, error) {
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, c.protocolError(fmt.Sprintf("failed to parse %s: %v", key, err))
	}
	if n < 0 || n > maxBinarySize {
		return 0, c.protocolError(fmt.Sprintf("%s out of range: %d", key, n))
	}
	return n, nil
}

func (c *Client) readBinary() ([]byte, int, error) {
	size := -1
	for {
		line, err := c.readLine()
		switch {
		case err != nil:
			return nil, 0, err

		// Check for the size key
		case strings.HasPrefix(line, "size: "):
			if size, err = c.parseBinarySize("size", line[6:]); err != nil {
				return nil, 0, err
			}

		// Check for the binary key
		case strings.HasPrefix(line, "binary: "):
			length, err := c.parseBinarySize("binary", line[8:])
			if err != nil {
				return nil, 0, err
			}

			// If no size is given, assume it's equal to the provided data's length
			if size < 0 {
				size = length
			}

			// The binary data must follow the 'binary:' key
			data, err := c.readBytes(length)
			if err != nil {
				return nil, 0, err
			}

			// The binary data must be followed by the "OK" line
			if s, err := c.readLine(); err != nil {
				return nil, 0, err
			} else if s != "OK" {
				return nil, 0, c.protocolError("expected 'OK', got " + s)
			}
			return data, size, nil

		// The response ended without binary data, e.g. readpicture for a song without a picture
		case line == "OK":
			return nil, 0, nil

		case line == "":
			return nil, 0, c.protocolError("no binary data found in response")
		}
	}
}

// CurrentSong returns information about the current song in the playlist.
func (c *Client) CurrentSong() (Attrs, error) {
	return c.Command("currentsong").Attrs()
}

// Status returns information about the current status of MPD.
func (c *Client) Status() (Attrs, error) {
	return c.Command("status").Attrs()
}

// Stats displays statistics (number of artists, songs, playtime, etc)
func (c *Client) Stats() (Attrs, error) {
	return c.Command("stats").Attrs()
}

func (c *Client) readOKLine(terminator string) (err error) {
	line, err := c.readLine()
	if err != nil {
		return
	}
	if line == terminator {
		return nil
	}
	return c.protocolError("unexpected response: " + line)
}

func (c *Client) idle(subsystems ...string) ([]string, error) {
	return c.Command("idle %s", Quoted(strings.Join(subsystems, " "))).Strings("changed")
}

//
// Playback control
//

// Next plays next song in the playlist.
func (c *Client) Next() error {
	return c.Command("next").OK()
}

// Pause pauses playback if pause is true; resumes playback otherwise.
func (c *Client) Pause(pause bool) error {
	if pause {
		return c.Command("pause 1").OK()
	}
	return c.Command("pause 0").OK()
}

// Play starts playing the song at playlist position pos. If pos is negative,
// start playing at the current position in the playlist.
func (c *Client) Play(pos int) error {
	if pos < 0 {
		return c.Command("play").OK()
	}
	return c.Command("play %d", pos).OK()
}

// Previous plays previous song in the playlist.
func (c *Client) Previous() error {
	return c.Command("previous").OK()
}

// SeekCur seeks to the position d within the current song.
// If relative is true, then the time is relative to the current playing position.
func (c *Client) SeekCur(d time.Duration, relative bool) error {
	if relative {
		return c.Command("seekcur %+f", d.Seconds()).OK()
	}
	return c.Command("seekcur %f", d.Seconds()).OK()
}

// Stop stops playback.
func (c *Client) Stop() error {
	return c.Command("stop").OK()
}

// SetVolume sets the volume to volume. The range of volume is 0-100.
func (c *Client) SetVolume(volume int) error {
	return c.Command("setvol %d", volume).OK()
}

// Random enables random playback, if random is true, disables it otherwise.
func (c *Client) Random(random bool) error {
	if random {
		return c.Command("random 1").OK()
	}
	return c.Command("random 0").OK()
}

// Repeat enables repeat mode, if repeat is true, disables it otherwise.
func (c *Client) Repeat(repeat bool) error {
	if repeat {
		return c.Command("repeat 1").OK()
	}
	return c.Command("repeat 0").OK()
}

// Single enables single song mode, if single is true, disables it otherwise.
func (c *Client) Single(single bool) error {
	if single {
		return c.Command("single 1").OK()
	}
	return c.Command("single 0").OK()
}

// Consume enables consume mode, if consume is true, disables it otherwise.
func (c *Client) Consume(consume bool) error {
	if consume {
		return c.Command("consume 1").OK()
	}
	return c.Command("consume 0").OK()
}

//
// Playlist related functions
//

// errNegativeStart is returned for a range of queue positions starting below zero
var errNegativeStart = errors.New("negative start index")

// rangeArg formats queue positions as a command argument. Positions count from 0, and start must not be negative. If
// end is negative, the argument means the single position start, otherwise the positions in [start, end). The rest of
// the range, e.g. whether end is beyond start, is checked by MPD.
//
// The functions taking start and end use this convention. Those for which it makes sense also accept both start and end
// negative, meaning the whole queue.
func rangeArg(start, end int) (string, error) {
	switch {
	case start < 0:
		return "", errNegativeStart
	case end < 0:
		return strconv.Itoa(start), nil
	default:
		return fmt.Sprintf("%d:%d", start, end), nil
	}
}

// PlaylistInfo returns attributes for songs in the queue, at the positions given by start and end (see rangeArg). If
// both are negative, it returns all songs.
func (c *Client) PlaylistInfo(start, end int) ([]Attrs, error) {
	if start < 0 && end < 0 {
		return c.Command("playlistinfo").AttrsList("file")
	}
	arg, err := rangeArg(start, end)
	if err != nil {
		return nil, err
	}
	return c.Command("playlistinfo %s", arg).AttrsList("file")
}

// Delete deletes the songs at the positions given by start and end (see rangeArg) from the queue.
func (c *Client) Delete(start, end int) error {
	arg, err := rangeArg(start, end)
	if err != nil {
		return err
	}
	return c.Command("delete %s", arg).OK()
}

// Move moves the songs at the positions given by start and end (see rangeArg) to position in the queue.
func (c *Client) Move(start, end, position int) error {
	arg, err := rangeArg(start, end)
	if err != nil {
		return err
	}
	return c.Command("move %s %d", arg, position).OK()
}

// MoveID moves songid to position on the plyalist.
func (c *Client) MoveID(songid, position int) error {
	return c.Command("moveid %d %d", songid, position).OK()
}

// Add adds the file/directory uri to playlist. Directories add recursively.
func (c *Client) Add(uri string) error {
	return c.Command("add %s", uri).OK()
}

// Clear clears the current playlist.
func (c *Client) Clear() error {
	return c.Command("clear").OK()
}

// Shuffle shuffles the songs at the positions given by start and end (see rangeArg) in the queue. If both are
// negative, it shuffles the whole queue.
func (c *Client) Shuffle(start, end int) error {
	if start < 0 && end < 0 {
		return c.Command("shuffle").OK()
	}
	arg, err := rangeArg(start, end)
	if err != nil {
		return err
	}
	return c.Command("shuffle %s", arg).OK()
}

// Database related commands

// Update updates MPD's database: find new files, remove deleted files, update
// modified files. uri is a particular directory or file to update. If it is an
// empty string, everything is updated.
//
// The returned jobID identifies the update job, enqueued by MPD.
func (c *Client) Update(uri string) (jobID int, err error) {
	return c.updateDB("update", uri)
}

// Rescan updates MPD's database like Update, but it also rescans unmodified
// files. uri is a particular directory or file to update. If it is an empty
// string, everything is updated.
//
// The returned jobID identifies the update job, enqueued by MPD.
func (c *Client) Rescan(uri string) (jobID int, err error) {
	return c.updateDB("rescan", uri)
}

// updateDB runs the update or rescan command (verb) for uri and returns the job ID of the database update.
func (c *Client) updateDB(verb, uri string) (int, error) {
	attrs, err := c.Command(verb+" %s", uri).Attrs()
	if err != nil {
		return 0, err
	}
	tok, ok := attrs["updating_db"]
	if !ok {
		return 0, responseError("%s did not return updating_db", verb)
	}
	jobID, err := strconv.Atoi(tok)
	if err != nil {
		return 0, responseError("invalid updating_db: %v", err)
	}
	return jobID, nil
}

// ListInfo lists the contents of the directory URI using MPD's lsinfo command.
func (c *Client) ListInfo(uri string) ([]Attrs, error) {
	id, err := c.cmd("lsinfo %s", quote(uri))
	if err != nil {
		return nil, err
	}
	c.text.StartResponse(id)
	defer c.text.EndResponse(id)
	attrs := []Attrs{}
	for {
		line, err := c.readLine()
		if err != nil {
			return nil, err
		}
		if line == "OK" {
			break
		}
		if strings.HasPrefix(line, "file: ") ||
			strings.HasPrefix(line, "directory: ") ||
			strings.HasPrefix(line, "playlist: ") {
			attrs = append(attrs, Attrs{})
		}
		if len(attrs) == 0 {
			return nil, c.protocolError("unexpected: " + line)
		}
		before, after, ok := strings.Cut(line, ": ")
		if !ok {
			return nil, c.protocolError("can't parse line: " + line)
		}
		attrs[len(attrs)-1].add(strings.ToLower(before), after)
	}
	return attrs, nil
}

// Find searches the library for songs and returns attributes for each matching song.
// The args are the raw arguments passed to MPD. For example, to search for
// songs that belong to a specific artist and album:
//
//	Find("artist", "Artist Name", "album", "Album Name")
//
// Searches are case sensitive. Use Search for case insensitive search.
func (c *Client) Find(args ...string) ([]Attrs, error) {
	return c.Command("find %s", Quoted(quoteArgs(args))).AttrsList("file")
}

// Search behaves exactly the same as Find, but the searches are not case sensitive.
func (c *Client) Search(args ...string) ([]Attrs, error) {
	return c.Command("search %s", Quoted(quoteArgs(args))).AttrsList("file")
}

// List searches the database for your query. You can use something simple like
// `artist` for your search, or something like `artist album <Album Name>` if
// you want the artist that has an album with a specified album name.
func (c *Client) List(args ...string) ([]string, error) {
	id, err := c.cmd("list %s", quoteArgs(args))
	if err != nil {
		return nil, err
	}
	c.text.StartResponse(id)
	defer c.text.EndResponse(id)

	var ret []string
	for {
		line, err := c.readLine()
		if err != nil {
			return nil, err
		}

		i := strings.Index(line, ": ")
		if i > 0 {
			ret = append(ret, line[i+2:])
		} else if line == "OK" {
			break
		} else {
			return nil, c.protocolError("can't parse line: " + line)
		}
	}
	return ret, nil
}

// Output related commands.

// ListOutputs lists all configured outputs with their name, id & enabled state.
func (c *Client) ListOutputs() ([]Attrs, error) {
	return c.Command("outputs").AttrsList("outputid")
}

// EnableOutput enables the audio output with the given id.
func (c *Client) EnableOutput(id int) error {
	return c.Command("enableoutput %d", id).OK()
}

// DisableOutput disables the audio output with the given id.
func (c *Client) DisableOutput(id int) error {
	return c.Command("disableoutput %d", id).OK()
}

// Stored playlists related commands

// ListPlaylists lists all stored playlists.
func (c *Client) ListPlaylists() ([]Attrs, error) {
	return c.Command("listplaylists").AttrsList("playlist")
}

// PlaylistContents returns a list of attributes for songs in the specified
// stored playlist.
func (c *Client) PlaylistContents(name string) ([]Attrs, error) {
	return c.Command("listplaylistinfo %s", name).AttrsList("file")
}

// PlaylistLoad loads the specfied playlist into the current queue.
// If start and end are non-negative, only songs in this range are loaded.
func (c *Client) PlaylistLoad(name string, start, end int) error {
	if start < 0 || end < 0 {
		return c.Command("load %s", name).OK()
	}
	return c.Command("load %s %d:%d", name, start, end).OK()
}

// PlaylistAdd adds a song identified by uri to a stored playlist identified
// by name.
func (c *Client) PlaylistAdd(name string, uri string) error {
	return c.Command("playlistadd %s %s", name, uri).OK()
}

// PlaylistRename renames the playlist identified by name to newName.
func (c *Client) PlaylistRename(name, newName string) error {
	return c.Command("rename %s %s", name, newName).OK()
}

// PlaylistRemove removes the playlist identified by name from the playlist
// directory.
func (c *Client) PlaylistRemove(name string) error {
	return c.Command("rm %s", name).OK()
}

// PlaylistSave saves the current playlist as name in the playlist directory.
func (c *Client) PlaylistSave(name string) error {
	return c.Command("save %s", name).OK()
}

// AlbumArt retrieves an album artwork image for a song with the given URI using MPD's albumart command.
func (c *Client) AlbumArt(uri string) ([]byte, error) {
	return c.readChunked("albumart", uri)
}

// ReadPicture retrieves the embedded album artwork image for a song with the given URI using MPD's readpicture command.
func (c *Client) ReadPicture(uri string) ([]byte, error) {
	return c.readChunked("readpicture", uri)
}

// readChunked runs the albumart or readpicture command (verb) for uri, requesting chunks until the whole picture has
// been read, and returns it.
func (c *Client) readChunked(verb, uri string) ([]byte, error) {
	offset := 0
	var data []byte
	for {
		chunk, size, err := c.Command(verb+" %s %d", uri, offset).Binary()
		if err != nil {
			return nil, err
		}

		// Accumulate the data. An empty chunk means there's no (more) data
		data = append(data, chunk...)
		offset = len(data)
		if len(chunk) == 0 || offset >= size {
			break
		}
	}
	return data, nil
}
