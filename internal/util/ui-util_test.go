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
	"strconv"
	"testing"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
)

func TestClearListStore(t *testing.T) {
	for _, rows := range []int{0, 1, 2, 100} {
		t.Run(strconv.Itoa(rows), func(t *testing.T) {
			store, err := gtk.ListStoreNew(glib.TYPE_STRING, glib.TYPE_BOOLEAN)
			if err != nil {
				t.Fatalf("ListStoreNew() failed: %v", err)
			}
			filter, err := store.FilterNew(nil)
			if err != nil {
				t.Fatalf("FilterNew() failed: %v", err)
			}
			filter.SetVisibleColumn(1)

			// Hide every third row
			visible := 0
			for i := range rows {
				if err := store.InsertWithValues(nil, -1, []int{0, 1}, []any{strconv.Itoa(i), i%3 != 0}); err != nil {
					t.Fatalf("InsertWithValues() failed: %v", err)
				}
				if i%3 != 0 {
					visible++
				}
			}
			if n := filter.IterNChildren(nil); n != visible {
				t.Fatalf("filter has %d rows before clearing, want %d", n, visible)
			}

			ClearListStore(store)

			if n := store.IterNChildren(nil); n != 0 {
				t.Errorf("store has %d rows after clearing, want 0", n)
			}
			if n := filter.IterNChildren(nil); n != 0 {
				t.Errorf("filter has %d rows after clearing, want 0", n)
			}
		})
	}
}
