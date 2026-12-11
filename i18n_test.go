/*
 *   Copyright 2026 Dmitry Kann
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

package main

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/yktoo/ymuse/internal/config"
)

// potFile is the translation template, which resources/scripts/update-pot fills from the .glade files only: strings
// translated in Go are added to it by hand
const potFile = "resources/i18n/ymuse.pot"

// poEntry is a message of a .po or .pot file
type poEntry struct {
	msgid  string
	msgstr string
	fuzzy  bool
}

// localCall is a glib.Local() call in the Go sources
type localCall struct {
	pos string   // Position of the call
	arg ast.Expr // The argument
}

func TestI18n_GoStringsInPot(t *testing.T) {
	// Every string translated in Go must be a message of the template, or it can never be translated
	pot := readPo(t, potFile)
	check := func(pos, msgid string) {
		if _, ok := pot[msgid]; !ok {
			t.Errorf("%s: %q is translated but missing from %s", pos, msgid, potFile)
		}
	}

	for _, call := range localCalls(t) {
		if s, ok := stringConstant(call.arg); ok {
			check(call.pos, s)
			continue
		}
		// Arguments other than literals are checked below by their source; any other is a string this test can't see
		switch src := exprSource(call.arg); src {
		case "config.MpdTrackAttributes[attrID].LongName", "config.MpdTrackAttributes[id].LongName", "attr.Name",
			"config.AppMetadata.Copyright":
		default:
			t.Errorf("%s: glib.Local(%s) translates a string this test doesn't know: check it here", call.pos, src)
		}
	}

	for id, attr := range config.MpdTrackAttributes {
		check("MpdTrackAttributes["+strconv.Itoa(id)+"].Name", attr.Name)
		check("MpdTrackAttributes["+strconv.Itoa(id)+"].LongName", attr.LongName)
	}
	check("AppMetadata.Copyright", config.AppMetadata.Copyright)
}

func TestI18n_Translations(t *testing.T) {
	// Report what each translation lacks. Missing, untranslated and fuzzy messages are shown in English, so they're
	// not errors, but obsolete ones are dropped by msgmerge and point at a template that changed without a merge
	pot := readPo(t, potFile)
	files, err := filepath.Glob("resources/i18n/*.po")
	if err != nil || len(files) == 0 {
		t.Fatalf("no translations found: %v", err)
	}
	for _, file := range files {
		po := readPo(t, file)
		var missing, untranslated, fuzzy int
		for msgid := range pot {
			switch e, ok := po[msgid]; {
			case !ok:
				missing++
			case e.msgstr == "":
				untranslated++
			case e.fuzzy:
				fuzzy++
			}
		}
		for msgid := range po {
			if _, ok := pot[msgid]; !ok {
				t.Errorf("%s: %q isn't in %s", file, msgid, potFile)
			}
		}
		if missing+untranslated+fuzzy > 0 {
			t.Logf("%s: of %d messages, %d missing, %d untranslated, %d fuzzy", file, len(pot), missing, untranslated, fuzzy)
		}
	}
}

// localCalls returns the glib.Local() calls of all non-test Go files of the module
func localCalls(t *testing.T) []localCall {
	t.Helper()
	var calls []localCall
	fset := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "dist") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || exprSource(call.Fun) != "glib.Local" {
				return true
			}
			if len(call.Args) != 1 {
				t.Errorf("%s: glib.Local() with %d arguments", fset.Position(call.Pos()), len(call.Args))
				return true
			}
			calls = append(calls, localCall{fset.Position(call.Pos()).String(), call.Args[0]})
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) == 0 {
		t.Fatal("no glib.Local() calls found")
	}
	return calls
}

// stringConstant returns the value of e if it's a string literal or a concatenation of them
func stringConstant(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.ParenExpr:
		return stringConstant(e.X)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		x, okX := stringConstant(e.X)
		y, okY := stringConstant(e.Y)
		return x + y, okX && okY
	}
	return "", false
}

// exprSource returns the source of a selector, identifier or index expression, like a.b[c].d, or "?" for other
// expressions
func exprSource(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return exprSource(e.X) + "." + e.Sel.Name
	case *ast.IndexExpr:
		return exprSource(e.X) + "[" + exprSource(e.Index) + "]"
	}
	return "?"
}

// readPo returns the messages of a .po or .pot file by msgid, except the header and obsolete ones. Strings must be on
// a single line each, possibly continued on the next lines, as written with --no-wrap or by msgmerge
func readPo(t *testing.T, file string) map[string]poEntry {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	entries := map[string]poEntry{}
	var cur poEntry
	var field *string // The string being read: msgid or msgstr
	var inEntry bool
	flush := func() {
		if inEntry && cur.msgid != "" {
			entries[cur.msgid] = cur
		}
		cur, field, inEntry = poEntry{}, nil, false
	}
	unquote := func(lineNum int, s string) string {
		u, err := strconv.Unquote(s)
		if err != nil {
			t.Fatalf("%s:%d: invalid string %s: %v", file, lineNum, s, err)
		}
		return u
	}

	sc := bufio.NewScanner(f)
	for lineNum := 1; sc.Scan(); lineNum++ {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, "#~"):
			// Obsolete message
			field = nil
		case strings.HasPrefix(line, "#,"):
			cur.fuzzy = cur.fuzzy || strings.Contains(line, "fuzzy")
		case strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "msgid "):
			if inEntry && field == &cur.msgstr {
				flush()
			}
			inEntry = true
			cur.msgid = unquote(lineNum, strings.TrimPrefix(line, "msgid "))
			field = &cur.msgid
		case strings.HasPrefix(line, "msgstr "):
			cur.msgstr = unquote(lineNum, strings.TrimPrefix(line, "msgstr "))
			field = &cur.msgstr
		case strings.HasPrefix(line, `"`) && field != nil:
			*field += unquote(lineNum, line)
		default:
			t.Fatalf("%s:%d: unsupported line %q", file, lineNum, line)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	flush()
	return entries
}
