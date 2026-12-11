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

package config

import (
	"strings"
	"testing"

	"github.com/yktoo/ymuse/internal/mpd"
)

// renderTitle renders the template text against the given track attributes
func renderTitle(t *testing.T, text string, attrs mpd.Attrs) string {
	t.Helper()
	tmpl, err := ParsePlayerTitleTemplate(text)
	if err != nil {
		t.Fatalf("ParsePlayerTitleTemplate() error = %v", err)
	}
	var b strings.Builder
	if err := tmpl.Execute(&b, attrs); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	return b.String()
}

func TestParsePlayerTitleTemplate_Default(t *testing.T) {
	text := newConfig().PlayerTitleTemplate
	tests := []struct {
		name  string
		attrs mpd.Attrs
		want  string
	}{
		{
			"tagged track",
			mpd.Attrs{"Title": "So What", "Artist": "Miles Davis", "Album": "Kind of Blue", "file": "jazz/01.flac"},
			"<big><b>So What</b></big>\nby <b>Miles Davis</b> from <b>Kind of Blue</b>",
		},
		{
			"partly tagged track",
			mpd.Attrs{"Artist": "Miles Davis", "file": "jazz/01.flac"},
			"<big><b>(unknown title)</b></big>\nby <b>Miles Davis</b> from <b>(unknown album)</b>",
		},
		{
			"stream",
			mpd.Attrs{"Name": "Radio One", "file": "http://radio/stream"},
			"<big><b>Radio One</b></big>",
		},
		{
			"untagged file",
			mpd.Attrs{"file": "jazz/kind of blue/01.flac"},
			"File <big><b>01.flac</b></big>\nfrom <b>jazz/kind of blue</b>",
		},
		{
			"stream without a name",
			mpd.Attrs{"file": "http://radio/live/hi.mp3"},
			"File <big><b>hi.mp3</b></big>\nfrom <b>http://radio/live</b>",
		},
		{"no track", mpd.Attrs{}, "<i>(no track)</i>"},
		{"nil attributes", nil, "<i>(no track)</i>"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := renderTitle(t, text, tt.attrs); got != tt.want {
				t.Errorf("rendered %q, want %q", got, tt.want)
			}
		})
	}
}

func TestParsePlayerTitleTemplate_EscapesValues(t *testing.T) {
	// The output is Pango markup: tag values must not be able to inject markup
	got := renderTitle(t, "<b>{{ .Title }}</b>", mpd.Attrs{"Title": "Rock & <i>Roll</i>"})
	if want := "<b>Rock &amp; &lt;i&gt;Roll&lt;/i&gt;</b>"; got != want {
		t.Errorf("rendered %q, want %q", got, want)
	}
}

func TestParsePlayerTitleTemplate_Invalid(t *testing.T) {
	for _, text := range []string{
		"{{ .Title",
		"{{ unknownFunc .Title }}",
		"{{ if .Title }}",
	} {
		if _, err := ParsePlayerTitleTemplate(text); err == nil {
			t.Errorf("ParsePlayerTitleTemplate(%q) succeeded, want error", text)
		}
	}
}
