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
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

// TestFinalizeOnMainLoop rebuilds a list box the way the library pane does while the garbage collector runs
// non-stop, so gotk3 finalizers keep releasing the widgets that were removed. With gotk3's default finalizer strategy
// this crashes GTK within seconds, as in https://github.com/yktoo/ymuse/issues/63
func TestFinalizeOnMainLoop(t *testing.T) {
	if testing.Short() {
		t.Skip("stress test")
	}

	// GTK must stay on one thread: the one that runs the main loop
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	gtk.Init(nil)

	// Count the finalizers run on the main loop
	prevStrategy := glib.FinalizerStrategy
	FinalizeOnMainLoop()
	onMainLoop := glib.FinalizerStrategy
	var finalized atomic.Int64
	glib.FinalizerStrategy = func(f glib.Finalizer) {
		onMainLoop(func() {
			finalized.Add(1)
			f()
		})
	}
	t.Cleanup(func() {
		runtime.GC()
		drainMainLoop()
		glib.FinalizerStrategy = prevStrategy
	})

	listBox, err := gtk.ListBoxNew()
	if err != nil {
		t.Fatalf("ListBoxNew() failed: %v", err)
	}

	// Collect garbage in the background until the test is over
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				runtime.GC()
			}
		}
	}()
	defer wg.Wait()
	defer close(done)

	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		ClearChildren(listBox.Container)
		for i := 0; i < 100; i++ {
			check, err := gtk.CheckButtonNew()
			if err != nil {
				t.Fatalf("CheckButtonNew() failed: %v", err)
			}
			if _, _, err := NewListBoxRow(listBox, false, "Row "+strconv.Itoa(i), "row", "folder", check); err != nil {
				t.Fatalf("NewListBoxRow() failed: %v", err)
			}
		}
		drainMainLoop()
	}

	if finalized.Load() == 0 {
		t.Error("no finalizer ran on the main loop")
	}
}

// drainMainLoop runs the pending main loop events, including idle callbacks
func drainMainLoop() {
	for gtk.EventsPending() {
		gtk.MainIterationDo(false)
	}
}
