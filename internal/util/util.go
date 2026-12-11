/*
 *   Copyright 2020 Dmitry Kann
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package util

import (
	"fmt"
	"html/template"
	"path"
	"strconv"
	"strings"
	"sync"

	"github.com/gotk3/gotk3/glib"
	"github.com/yktoo/ymuse/internal/mpd"
)

var (
	locDay  string
	locDays string
	locOnce sync.Once
)

// AtoiDef converts a string into an int, returning the given default value if conversion failed
func AtoiDef(s string, def int) int {
	if i, err := strconv.Atoi(s); err == nil {
		return i
	}
	return def
}

// ParseFloatDef converts a string into a float64, returning the given default value if conversion failed
func ParseFloatDef(s string, def float64) float64 {
	if f, err := strconv.ParseFloat(s, 32); err == nil {
		return f
	}
	return def
}

// ParseLeadingNumberDef returns the decimal number s starts with, ignoring leading and trailing spaces and anything
// after the number, or def if s doesn't start with one. Tag values often hold more than a number: a date like
// "1980-07-25" gives 1980, a disc "3/12" gives 3
func ParseLeadingNumberDef(s string, def float64) float64 {
	s = strings.TrimSpace(s)
	isDigit := func(i int) bool { return i < len(s) && s[i] >= '0' && s[i] <= '9' }

	// Optional sign, then digits, then optionally a fraction
	end := 0
	if end < len(s) && (s[end] == '-' || s[end] == '+') {
		end++
	}
	start := end
	for isDigit(end) {
		end++
	}
	if end < len(s) && s[end] == '.' && isDigit(end+1) {
		for end++; isDigit(end); end++ {
		}
	}
	if end == start {
		return def
	}
	f, err := strconv.ParseFloat(s[:end], 64)
	if err != nil {
		return def
	}
	return f
}

// FormatSeconds formats a number seconds as a string
func FormatSeconds(seconds float64) string {
	// Make sure localised strings are fetched
	locOnce.Do(func() {
		locDay = glib.Local("one day")
		locDays = glib.Local("days")
	})

	minutes, secs := int(seconds)/60, int(seconds)%60
	hours, mins := minutes/60, minutes%60
	days, hrs := hours/24, hours%24
	switch {
	case days > 1:
		return fmt.Sprintf("%d %s %d:%02d:%02d", days, locDays, hrs, mins, secs)
	case days == 1:
		return fmt.Sprintf("%s %d:%02d:%02d", locDay, hrs, mins, secs)
	case hours >= 1:
		return fmt.Sprintf("%d:%02d:%02d", hrs, mins, secs)
	default:
		return fmt.Sprintf("%d:%02d", mins, secs)
	}
}

// FormatSecondsStr formats a number seconds as a string given string input
func FormatSecondsStr(seconds string) string {
	if f := ParseFloatDef(seconds, -1); f >= 0 {
		return FormatSeconds(f)
	}
	return ""
}

// Default returns a default value if no value is set
func Default(def string, value any) string {
	if set, ok := template.IsTrue(value); ok && set {
		return fmt.Sprint(value)
	}
	return def
}

// IsStreamURI returns whether the given URI refers to an Internet stream
func IsStreamURI(uri string) bool {
	return strings.HasPrefix(uri, "http://") || strings.HasPrefix(uri, "https://")
}

// splitStreamURI splits a stream URI into its "scheme://" prefix and the rest, without any query or fragment. ok is
// false if the URI isn't a stream one
func splitStreamURI(uri string) (prefix, rest string, ok bool) {
	if !IsStreamURI(uri) {
		return "", "", false
	}
	i := strings.Index(uri, "://") + 3
	prefix, rest = uri[:i], uri[i:]
	if j := strings.IndexAny(rest, "?#"); j >= 0 {
		rest = rest[:j]
	}
	return prefix, rest, true
}

// URIDir returns all but the last element of the URI, like path.Dir, but keeps stream URIs intact (path.Dir would
// turn "http://host/stream" into "http:/host"). A stream URI without a path yields the URI without query or fragment
func URIDir(uri string) string {
	prefix, rest, ok := splitStreamURI(uri)
	if !ok {
		return path.Dir(uri)
	}
	if i := strings.LastIndex(rest, "/"); i >= 0 {
		rest = rest[:i]
	}
	return prefix + rest
}

// URIBase returns the last element of the URI, like path.Base, but ignores any query or fragment of a stream URI. A
// stream URI without a path yields its host
func URIBase(uri string) string {
	_, rest, ok := splitStreamURI(uri)
	if !ok {
		return path.Base(uri)
	}
	return path.Base(rest)
}

// MapAttrsToSlice converts a list of Attrs into a string slice by extracting only the provided attribute
func MapAttrsToSlice(attrs []mpd.Attrs, attr string) []string {
	r := make([]string, len(attrs))
	for i, a := range attrs {
		r[i] = a[attr]
	}
	return r
}

func MaxInt(a, b int) int {
	if a < b {
		return b
	}
	return a
}
