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

package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sync"

	"github.com/gotk3/gotk3/glib"
	"github.com/yktoo/ymuse/internal/util"
)

// AppMetadata stores application-wide metadata such as version, license etc.
var AppMetadata = &struct {
	Version   string
	BuildDate string
	Name      string
	Icon      string
	Copyright string
	URL       string
	URLLabel  string
	ID        string
	License   string
}{
	Name:      "Ymuse",
	Icon:      "com.yktoo.ymuse",
	Copyright: "Written by Dmitry Kann",
	URL:       "https://yktoo.com",
	URLLabel:  "yktoo.com",
	ID:        "com.yktoo.ymuse",
	License: "Licensed under the Apache License, Version 2.0 (the \"License\");\n" +
		"you may not use this file except in compliance with the License.\n" +
		"You may obtain a copy of the License at\n" +
		"    http://www.apache.org/licenses/LICENSE-2.0\n" +
		"\n" +
		"Unless required by applicable law or agreed to in writing, software\n" +
		"distributed under the License is distributed on an \"AS IS\" BASIS,\n" +
		"WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.\n" +
		"See the License for the specific language governing permissions and\n" +
		"limitations under the License.\n",
}

// Dimensions represents window dimensions
type Dimensions struct {
	X, Y, Width, Height int  // Position and size of the window when not maximized
	Maximized           bool // Whether the window is maximized
}

// ColumnSpec describes settings for a queue column
type ColumnSpec struct {
	ID    int // Column ID
	Width int // Column width, if differs from the default, otherwise 0
}

// StreamSpec describes settings for an Internet stream
type StreamSpec struct {
	Name string // Stream name
	URI  string // Stream URI
}

// Config represents (storable) application configuration
type Config struct {
	MpdNetwork             string       // Network to use to connect to MPD, either 'tcp' or 'unix'
	MpdSocketPath          string       // Path to the MPD's Unix socket (only if MpdNetwork == 'unix')
	MpdHost                string       // MPD's IP address or hostname (only if MpdNetwork == 'tcp')
	MpdPort                int          // MPD's port number (only if MpdNetwork == 'tcp')
	MpdPassword            string       // MPD's password (optional)
	MpdAutoConnect         bool         // Whether to automatically connect to MPD on startup
	MpdAutoReconnect       bool         // Whether to automatically reconnect to MPD after connection is lost
	QueueColumns           []ColumnSpec // Displayed queue columns
	QueueToolbar           bool         // Whether the queue toolbar is visible
	DefaultSortAttrID      int          // ID of MPD attribute used as a default for queue sorting
	TrackDefaultReplace    bool         // Whether the default action for double-clicking a track is replace rather than append
	PlaylistDefaultReplace bool         // Whether the default action for double-clicking a playlist is replace rather than append
	StreamDefaultReplace   bool         // Whether the default action for double-clicking a stream is replace rather than append
	PlayerSeekDuration     int          // Number of seconds to seek back/forward at a time, while playing
	PlayerTitleTemplate    string       // Track's title formatting template for the player
	PlayerAlbumArtTracks   bool         // Whether to display the current track's album art in the player
	PlayerAlbumArtStreams  bool         // Whether to display the current stream's album art in the player
	PlayerAlbumArtSize     int          // Size of the album art image in the player, in pixels
	SwitchToOnQueueReplace bool         // Whether to switch to the Queue tab after the queue has been replaced
	PlayOnQueueReplace     bool         // Whether to start playback after the queue has been replaced
	MaxSearchResults       int          // Maximum number of displayed search results
	Streams                []StreamSpec // Registered stream specifications
	LibraryPath            string       // Last selected library path

	MainWindowDimensions Dimensions // Main window dimensions
}

// Config singleton with all settings
var config *Config
var once sync.Once

// GetConfig returns a global Config instance
func GetConfig() *Config {
	// Load the config from the file
	once.Do(func() {
		// Instantiate a config
		config = newConfig()
		// Load the config from the default file, if any
		config.Load()
	})
	return config
}

// newConfig initialises and returns a config instance with all the defaults
func newConfig() *Config {
	return &Config{
		MpdNetwork:       "tcp",
		MpdSocketPath:    os.Getenv("XDG_RUNTIME_DIR") + "/mpd/socket",
		MpdHost:          os.Getenv("MPD_HOST"),
		MpdPort:          util.AtoiDef(os.Getenv("MPD_PORT"), 6600),
		MpdPassword:      "",
		MpdAutoConnect:   true,
		MpdAutoReconnect: true,
		QueueColumns: []ColumnSpec{
			{ID: MTAttrArtist},
			{ID: MTAttrYear},
			{ID: MTAttrAlbum},
			{ID: MTAttrDisc},
			{ID: MTAttrNumber},
			{ID: MTAttrTrack},
			{ID: MTAttrLength},
			{ID: MTAttrGenre},
		},
		QueueToolbar:           true,
		DefaultSortAttrID:      MTAttrPath,
		TrackDefaultReplace:    false,
		PlaylistDefaultReplace: true,
		StreamDefaultReplace:   true,
		PlayerSeekDuration:     5,
		PlayerTitleTemplate: glib.Local(
			"{{- if or .Title .Album | or .Artist -}}\n" +
				"<big><b>{{ .Title | default \"(unknown title)\" }}</b></big>\n" +
				"by <b>{{ .Artist | default \"(unknown artist)\" }}</b> from <b>{{ .Album | default \"(unknown album)\" }}</b>\n" +
				"{{- else if .Name -}}\n" +
				"<big><b>{{ .Name }}</b></big>\n" +
				"{{- else if .file -}}\n" +
				"File <big><b>{{ .file | basename }}</b></big>\n" +
				"from <b>{{ .file | dirname }}</b>\n" +
				"{{- else -}}\n" +
				"<i>(no track)</i>\n" +
				"{{- end -}}\n"),
		PlayerAlbumArtTracks:   true,
		PlayerAlbumArtStreams:  false,
		PlayerAlbumArtSize:     80,
		SwitchToOnQueueReplace: true,
		PlayOnQueueReplace:     false,
		MaxSearchResults:       500,
		Streams: []StreamSpec{
			{Name: "BBC World News", URI: "http://stream.live.vc.bbcmedia.co.uk/bbc_world_service"},
		},
		MainWindowDimensions: Dimensions{X: -1, Y: -1, Width: -1, Height: -1},
	}
}

// Load reads the config from the default file
func (c *Config) Load() {
	c.loadFile(c.getConfigFile())
}

// loadFile reads the config from the given file, leaving the current values intact for any setting it lacks, then
// corrects any invalid value. A missing file is not an error; a file that can't be read or parsed as a whole changes
// nothing
func (c *Config) loadFile(file string) {
	// Try to read the file
	data, err := os.ReadFile(file)

	// Ignore if the file isn't there
	if errors.Is(err, os.ErrNotExist) {
		return
	}

	// Warn on any other error
	if errCheck(err, "Couldn't read file") {
		return
	}

	// Unmarshal into a copy, as json.Unmarshal goes on after a value of a wrong type, leaving the config half-loaded.
	// Unmarshalling a JSON array reuses the slice's backing array, so the lists must be copies too
	loaded := *c
	loaded.QueueColumns = slices.Clone(c.QueueColumns)
	loaded.Streams = slices.Clone(c.Streams)
	if errCheck(json.Unmarshal(data, &loaded), "json.Unmarshal() failed") {
		return
	}
	loaded.normalize()
	*c = loaded
	log.Debugf("Loaded configuration from %s", file)
}

// normalize replaces invalid values, which a hand-edited file may contain, with the defaults
func (c *Config) normalize() {
	def := newConfig()
	if c.MpdNetwork != "tcp" && c.MpdNetwork != "unix" {
		log.Warningf("Invalid MpdNetwork %q, using %q", c.MpdNetwork, def.MpdNetwork)
		c.MpdNetwork = def.MpdNetwork
	}
	fixRange("MpdPort", &c.MpdPort, 1, 65535, def.MpdPort)
	fixRange("PlayerSeekDuration", &c.PlayerSeekDuration, 1, 3600, def.PlayerSeekDuration)
	// The same range as in the preferences dialog
	fixRange("PlayerAlbumArtSize", &c.PlayerAlbumArtSize, 50, 500, def.PlayerAlbumArtSize)
	fixRange("MaxSearchResults", &c.MaxSearchResults, 1, 1_000_000, def.MaxSearchResults)
	if _, ok := MpdTrackAttributes[c.DefaultSortAttrID]; !ok {
		log.Warningf("Invalid DefaultSortAttrID %d, using %d", c.DefaultSortAttrID, def.DefaultSortAttrID)
		c.DefaultSortAttrID = def.DefaultSortAttrID
	}

	// A missing column list means the default columns, whereas an empty one is the user's choice. Drop columns that
	// don't exist or repeat
	if c.QueueColumns == nil {
		log.Warning("No QueueColumns, using the default ones")
		c.QueueColumns = def.QueueColumns
	}
	seen := map[int]bool{}
	c.QueueColumns = slices.DeleteFunc(c.QueueColumns, func(col ColumnSpec) bool {
		if _, ok := MpdTrackAttributes[col.ID]; !ok || seen[col.ID] {
			log.Warningf("Dropping invalid or repeated queue column %d", col.ID)
			return true
		}
		seen[col.ID] = true
		return false
	})
	for i := range c.QueueColumns {
		c.QueueColumns[i].Width = max(c.QueueColumns[i].Width, 0)
	}
	if c.Streams == nil {
		c.Streams = []StreamSpec{}
	}
}

// MpdNetworkAddress returns the MPD network and the address string
func (c *Config) MpdNetworkAddress() (string, string) {
	if c.MpdNetwork == "unix" {
		return "unix", c.MpdSocketPath
	}
	return "tcp", fmt.Sprintf("%s:%d", c.MpdHost, c.MpdPort)
}

// Save writes out the config to the default file
func (c *Config) Save() {
	c.saveFile(c.getConfigFile())
}

// saveFile writes out the config to the given file, creating its directory if needed. The file is replaced atomically,
// so that a failed save leaves the previous one intact, and it's readable by the user only, as it may hold the MPD
// password
func (c *Config) saveFile(file string) {
	// Create the config directory if it doesn't exist
	if errCheck(os.MkdirAll(path.Dir(file), 0755), "MkdirAll() failed") {
		return
	}

	// Serialise the config
	data, err := json.MarshalIndent(c, "", "    ")
	if errCheck(err, "json.MarshalIndent() failed") {
		return
	}

	// Save the config
	if !errCheck(writeFileAtomic(file, data), "Couldn't write the config file") {
		log.Debugf("Saved configuration to %s", file)
	}
}

// getConfigDir returns the full path to the config directory
func (c *Config) getConfigDir() string {
	return path.Join(glib.GetUserConfigDir(), "ymuse")
}

// getConfigFile returns the full path of the config file
func (c *Config) getConfigFile() string {
	return path.Join(c.getConfigDir(), "config.json")
}

// fixRange replaces *value with def, if it's outside [lower, upper]
func fixRange(name string, value *int, lower, upper, def int) {
	if *value < lower || *value > upper {
		log.Warningf("Invalid %s %d, using %d", name, *value, def)
		*value = def
	}
}

// writeFileAtomic replaces file with data, readable and writable by the user only. It writes a temporary file in the
// same directory first, then renames it over the original. If file is a symlink, the file it points to is replaced
func writeFileAtomic(file string, data []byte) (err error) {
	if target, err := filepath.EvalSymlinks(file); err == nil {
		file = target
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// CreateTemp creates the file with mode 0600
	f, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), file)
}
