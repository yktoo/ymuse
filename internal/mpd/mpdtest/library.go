// Copyright 2026 Dmitry Kann. All rights reserved.
// Use of this source code is governed by the MIT
// license that can be found in the LICENSE file.

package mpdtest

import (
	"fmt"
	"net/textproto"
	"slices"
	"strings"
)

// Tag is a tag of a Song: its MPD name (Artist, Title…) and value.
type Tag struct {
	Name, Value string
}

// Song is a library entry for the Library option.
type Song struct {
	File     string
	Duration int   // In seconds; 0 if unknown
	Tags     []Tag // In the order MPD reports them. A tag may occur more than once, as MPD reports multi-valued tags
}

// generatedLibrary returns the library used without the Library option: 100 songs with two genres, five artists, and
// every tenth song without an artist
func generatedLibrary() []Song {
	songs := make([]Song, 100)
	for i := range songs {
		songs[i] = Song{File: fmt.Sprintf("song%04d.ogg", i), Duration: 60 + i}
		if i%10 != 9 {
			songs[i].Tags = append(songs[i].Tags, Tag{"Artist", fmt.Sprintf("Artist %d", i%5)})
		}
		songs[i].Tags = append(songs[i].Tags, Tag{"Genre", []string{"Rock", "Jazz"}[i%2]})
	}
	return songs
}

// values returns the song's values of the tag name, which may be "file". A missing tag has a single, empty value, as
// MPD's find "Artist" "" matches songs without an artist
func (song Song) values(name string) []string {
	if name == "file" {
		return []string{song.File}
	}
	var vals []string
	for _, t := range song.Tags {
		if t.Name == name {
			vals = append(vals, t.Value)
		}
	}
	if vals == nil {
		vals = []string{""}
	}
	return vals
}

// writeSong writes the song's attributes, as MPD does in find, playlistinfo and the like
func writeSong(p *textproto.Conn, song Song) {
	printf(p, "file: %s", song.File)
	for _, t := range song.Tags {
		printf(p, "%s: %s", t.Name, t.Value)
	}
	if song.Duration > 0 {
		printf(p, "Time: %d", song.Duration)
		printf(p, "duration: %d.000", song.Duration)
	}
}

// knownTags lists the tags filters accept, by their lowercase name
var knownTags = map[string]string{
	"file":        "file",
	"any":         "any",
	"artist":      "Artist",
	"albumartist": "AlbumArtist",
	"album":       "Album",
	"title":       "Title",
	"track":       "Track",
	"genre":       "Genre",
	"date":        "Date",
	"composer":    "Composer",
	"performer":   "Performer",
	"disc":        "Disc",
	"name":        "Name",
}

// filter tells whether a song matches
type filter func(song Song) bool

// parseFilter parses the filter of find, search, findadd and list: either a single filter expression, or tag/value
// pairs (the old syntax). fold makes the match case-insensitive, as in search; old-syntax values then match as
// substrings, otherwise exactly. On error, it returns an ACK message
func parseFilter(args []string, fold bool) (filter, string) {
	if len(args) == 1 && strings.HasPrefix(args[0], "(") {
		ep := exprParser{s: args[0], fold: fold}
		f, err := ep.parse()
		if err == "" {
			ep.skipSpace()
			if ep.i < len(ep.s) {
				err = "Unparsed garbage after expression"
			}
		}
		return f, err
	}
	if len(args) == 0 || len(args)%2 != 0 {
		return nil, "Incorrect number of filter arguments"
	}
	var parts []filter
	for i := 0; i < len(args); i += 2 {
		tag, ok := knownTags[strings.ToLower(args[i])]
		if !ok {
			return nil, "Unknown filter type: " + args[i]
		}
		op := "=="
		if fold {
			op = "contains"
		}
		parts = append(parts, tagFilter(tag, op, args[i+1], fold))
	}
	return allOf(parts), ""
}

// allOf returns a filter matching songs that all filters match
func allOf(filters []filter) filter {
	return func(song Song) bool {
		for _, f := range filters {
			if !f(song) {
				return false
			}
		}
		return true
	}
}

// tagFilter returns a filter comparing the tag's values with value using op. The "any" tag stands for every tag of the
// song, but not its file name, as in MPD
func tagFilter(tag, op, value string, fold bool) filter {
	norm := func(v string) string {
		if fold {
			return strings.ToLower(v)
		}
		return v
	}
	value = norm(value)
	match := func(v string) bool {
		v = norm(v)
		switch op {
		case "contains":
			return strings.Contains(v, value)
		case "starts_with":
			return strings.HasPrefix(v, value)
		default: // == and !=, where != negates the result below
			return v == value
		}
	}
	return func(song Song) bool {
		var vals []string
		if tag == "any" {
			for _, t := range song.Tags {
				vals = append(vals, t.Value)
			}
		} else {
			vals = song.values(tag)
		}
		found := slices.ContainsFunc(vals, match)
		if op == "!=" {
			return !found
		}
		return found
	}
}

// exprParser parses an MPD filter expression: (TAG OP "VALUE"), where OP is ==, !=, contains or starts_with, or a
// parenthesised list of expressions joined with AND
type exprParser struct {
	s    string
	i    int
	fold bool
}

func (ep *exprParser) skipSpace() {
	for ep.i < len(ep.s) && ep.s[ep.i] == ' ' {
		ep.i++
	}
}

// word reads characters up to the next space or closing parenthesis
func (ep *exprParser) word() string {
	start := ep.i
	for ep.i < len(ep.s) && ep.s[ep.i] != ' ' && ep.s[ep.i] != ')' {
		ep.i++
	}
	return ep.s[start:ep.i]
}

// quoted reads a value in single or double quotes, in which a backslash escapes the next character
func (ep *exprParser) quoted() (string, bool) {
	if ep.i >= len(ep.s) || (ep.s[ep.i] != '"' && ep.s[ep.i] != '\'') {
		return "", false
	}
	q := ep.s[ep.i]
	ep.i++
	var b strings.Builder
	for ep.i < len(ep.s) {
		c := ep.s[ep.i]
		ep.i++
		switch {
		case c == q:
			return b.String(), true
		case c == '\\' && ep.i < len(ep.s):
			b.WriteByte(ep.s[ep.i])
			ep.i++
		default:
			b.WriteByte(c)
		}
	}
	return "", false
}

func (ep *exprParser) parse() (filter, string) {
	ep.skipSpace()
	if ep.i >= len(ep.s) || ep.s[ep.i] != '(' {
		return nil, "'(' expected"
	}
	ep.i++
	ep.skipSpace()

	// A list of expressions joined with AND
	if ep.i < len(ep.s) && ep.s[ep.i] == '(' {
		var parts []filter
		for {
			f, err := ep.parse()
			if err != "" {
				return nil, err
			}
			parts = append(parts, f)
			ep.skipSpace()
			if !strings.HasPrefix(ep.s[ep.i:], "AND ") {
				break
			}
			ep.i += len("AND ")
		}
		if ep.i >= len(ep.s) || ep.s[ep.i] != ')' {
			return nil, "')' expected"
		}
		ep.i++
		return allOf(parts), ""
	}

	// A single comparison
	name := ep.word()
	tag, ok := knownTags[strings.ToLower(name)]
	if !ok {
		return nil, "Unknown filter type: " + name
	}
	ep.skipSpace()
	op := ep.word()
	if op != "==" && op != "!=" && op != "contains" && op != "starts_with" {
		return nil, "Unknown filter operator: " + op
	}
	ep.skipSpace()
	value, ok := ep.quoted()
	if !ok {
		return nil, "Quoted string expected"
	}
	ep.skipSpace()
	if ep.i >= len(ep.s) || ep.s[ep.i] != ')' {
		return nil, "')' expected"
	}
	ep.i++
	return tagFilter(tag, op, value, ep.fold), ""
}
