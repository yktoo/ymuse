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

package player

import (
	"encoding/xml"
	"io"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gotk3/gotk3/gtk"
)

// gladeHandlers returns the sorted, de-duplicated signal handler names referenced in the given Glade content
func gladeHandlers(t *testing.T, content string) []string {
	t.Helper()
	set := map[string]bool{}
	dec := xml.NewDecoder(strings.NewReader(content))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("failed to parse Glade XML: %v", err)
		}
		if el, ok := tok.(xml.StartElement); ok && el.Name.Local == "signal" {
			for _, a := range el.Attr {
				if a.Name.Local == "handler" {
					set[a.Value] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(set))
}

// TestGladeBindings verifies, for every embedded Glade file, that the struct the code binds it to finds all its
// widgets with the right types, and that the code's signal handler map matches the handlers the file references
func TestGladeBindings(t *testing.T) {
	gtk.Init(nil)

	mainWindow := &MainWindow{}
	prefsDialog := &PrefsDialog{}
	outputsDialog := &OutputsDialog{}
	tests := []struct {
		name     string
		content  string
		target   any
		handlers map[string]any // nil if the code connects no signals for this file
	}{
		{"player.glade", playerGlade, mainWindow, mainWindow.signalHandlers()},
		{"prefs.glade", prefsGlade, prefsDialog, prefsDialog.signalHandlers(func() {})},
		{"outputs.glade", outputsGlade, outputsDialog, outputsDialog.signalHandlers()},
		{"mpd-info.glade", mpdInfoGlade, &MPDInfoDialog{}, nil},
		{"shortcuts.glade", shortcutsGlade, &shortcutsWindow{}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := NewBuilder(tt.content)
			if err != nil {
				t.Fatalf("NewBuilder() error = %v", err)
			}
			if err := b.BindWidgets(tt.target); err != nil {
				t.Fatalf("BindWidgets(%T) error = %v", tt.target, err)
			}

			// Every bound field must be set
			v := reflect.ValueOf(tt.target).Elem()
			for i := range v.NumField() {
				if f := v.Field(i); f.CanSet() && f.IsNil() {
					t.Errorf("field %s is nil after BindWidgets()", v.Type().Field(i).Name)
				}
			}

			// Signal handlers in the Glade file and in the code must match both ways
			want := gladeHandlers(t, tt.content)
			got := slices.Sorted(maps.Keys(tt.handlers))
			for _, h := range want {
				if _, ok := tt.handlers[h]; !ok {
					t.Errorf("Glade references handler %q, which the code doesn't connect", h)
				}
			}
			for _, h := range got {
				if !slices.Contains(want, h) {
					t.Errorf("code connects handler %q, which Glade doesn't reference", h)
				}
				if fn := reflect.ValueOf(tt.handlers[h]); fn.Kind() != reflect.Func || fn.IsNil() {
					t.Errorf("handler %q is %T, want a non-nil func", h, tt.handlers[h])
				}
			}
		})
	}
}
