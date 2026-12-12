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
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gotk3/gotk3/glib"
	"github.com/gotk3/gotk3/gtk"
	"github.com/yktoo/ymuse/internal/mpd"
	"github.com/yktoo/ymuse/internal/util"
)

// decoderLabelMaxChars is the width, in characters, at which the decoder plugins' suffixes and MIME types wrap. Some
// plugins have hundreds of them (ffmpeg), which on a single line make the dialog too wide to display
const decoderLabelMaxChars = 50

// MPDInfoDialog represents the MPD information dialog, its widgets are bound from mpd-info.glade
type MPDInfoDialog struct {
	MPDInfoDialog           *gtk.MessageDialog
	PropertyGrid            *gtk.Grid
	DaemonVersionLabel      *gtk.Label
	NumberOfArtistsLabel    *gtk.Label
	NumberOfAlbumsLabel     *gtk.Label
	NumberOfTracksLabel     *gtk.Label
	TotalPlayingTimeLabel   *gtk.Label
	LastDatabaseUpdateLabel *gtk.Label
	DaemonUptimeLabel       *gtk.Label
	ListeningTimeLabel      *gtk.Label
	DecoderPluginsExpander  *gtk.Expander
	DecoderPluginsGrid      *gtk.Grid
}

// ShowMPDInfoDialog fetches information from MPD, then creates, shows and disposes of an MPD information dialog
// instance. It does nothing if there's no connection
func ShowMPDInfoDialog(parent gtk.IWindow, c *Connector) {
	// Fetch information
	var version string
	var stats mpd.Attrs
	var decoders []mpd.Attrs
	var err error
	c.IfConnected(func(client *mpd.Client) {
		// Fetch client version
		version = client.Version()
		// Fetch stats
		stats, err = client.Stats()
		if errCheck(err, "Stats() failed") {
			return
		}
		// Fetch decoder configuration
		decoders, err = client.Command("decoders").AttrsList("plugin")
		errCheck(err, "Command(decoders) failed")
	})
	if err != nil {
		util.ErrorDialog(parent, fmt.Sprintf("%v: %v", glib.Local("Failed to retrieve information from MPD"), err))
		return
	}
	if stats == nil {
		return
	}

	// Load the dialog layout and map the widgets
	d := &MPDInfoDialog{}
	builder, err := NewBuilder(mpdInfoGlade)
	if err == nil {
		err = builder.BindWidgets(d)
	}
	if errCheck(err, "ShowMPDInfoDialog(): failed to initialise dialog") {
		util.ErrorDialog(parent, fmt.Sprintf("%v: %v", glib.Local("Failed to load UI widgets"), err))
		return
	}
	defer d.MPDInfoDialog.Destroy()

	// Set up and show the dialog
	d.setProperties(version, stats)
	d.addDecoderPlugins(decoders)
	d.MPDInfoDialog.SetTransientFor(parent)
	d.MPDInfoDialog.ShowAll()
	d.MPDInfoDialog.Run()
}

// addDecoderPlugins adds a row to the decoder grid for each decoder plugin, with its name, file suffixes and MIME types
func (d *MPDInfoDialog) addDecoderPlugins(decoders []mpd.Attrs) {
	for i, decoder := range decoders {
		name := util.NewLabel(decoder["plugin"])
		name.SetYAlign(0)
		d.DecoderPluginsGrid.Attach(name, 0, i, 1, 1)
		if s, ok := decoder["suffix"]; ok {
			// Multiple suffixes are joined with "; ", prefix each one with a dot. Lines don't break before a dot, not even
			// after a space, unless there's a zero-width space in between
			s = "." + strings.ReplaceAll(s, "; ", "; \u200b.")
			d.DecoderPluginsGrid.Attach(util.NewWrappedLabel(s, decoderLabelMaxChars), 1, i, 1, 1)
		}
		if s, ok := decoder["mime_type"]; ok {
			d.DecoderPluginsGrid.Attach(util.NewWrappedLabel(s, decoderLabelMaxChars), 2, i, 1, 1)
		}
	}
}

// setProperties fills in the daemon version and statistics
func (d *MPDInfoDialog) setProperties(version string, stats mpd.Attrs) {
	// Parse DB update time
	updateTime := glib.Local("(unknown)")
	if i, err := strconv.ParseInt(stats["db_update"], 10, 64); err == nil {
		updateTime = time.Unix(i, 0).Format("2006-01-02 15:04:05")
	}

	d.DaemonVersionLabel.SetLabel(version)
	d.NumberOfArtistsLabel.SetLabel(stats["artists"])
	d.NumberOfAlbumsLabel.SetLabel(stats["albums"])
	d.NumberOfTracksLabel.SetLabel(stats["songs"])
	d.TotalPlayingTimeLabel.SetLabel(util.FormatSecondsStr(stats["db_playtime"]))
	d.LastDatabaseUpdateLabel.SetLabel(updateTime)
	d.DaemonUptimeLabel.SetLabel(util.FormatSecondsStr(stats["uptime"]))
	d.ListeningTimeLabel.SetLabel(util.FormatSecondsStr(stats["playtime"]))
}
