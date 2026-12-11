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
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestNewConfig_Environment(t *testing.T) {
	t.Setenv("MPD_HOST", "music.local")
	t.Setenv("MPD_PORT", "6601")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1234")
	c := newConfig()
	if c.MpdHost != "music.local" || c.MpdPort != 6601 || c.MpdSocketPath != "/run/user/1234/mpd/socket" {
		t.Errorf("newConfig() = host %q, port %d, socket %q", c.MpdHost, c.MpdPort, c.MpdSocketPath)
	}

	// An invalid port falls back to the default
	t.Setenv("MPD_PORT", "http")
	if c := newConfig(); c.MpdPort != 6600 {
		t.Errorf("newConfig() with invalid MPD_PORT: port = %d, want 6600", c.MpdPort)
	}
}

func TestNewConfig_Defaults(t *testing.T) {
	c := newConfig()
	if len(c.QueueColumns) == 0 {
		t.Fatal("no default queue columns")
	}
	for _, col := range c.QueueColumns {
		if _, ok := MpdTrackAttributes[col.ID]; !ok {
			t.Errorf("default queue column refers to unknown attribute %d", col.ID)
		}
	}
	if _, ok := MpdTrackAttributes[c.DefaultSortAttrID]; !ok {
		t.Errorf("DefaultSortAttrID refers to unknown attribute %d", c.DefaultSortAttrID)
	}
	if _, err := ParsePlayerTitleTemplate(c.PlayerTitleTemplate); err != nil {
		t.Errorf("default player title template doesn't parse: %v", err)
	}
	if d := c.MainWindowDimensions; d.Width != -1 || d.Height != -1 || d.Maximized {
		t.Errorf("default window dimensions = %+v, want unset", d)
	}
}

func TestConfig_MpdNetworkAddress(t *testing.T) {
	tests := []struct {
		name        string
		cfg         Config
		wantNetwork string
		wantAddress string
	}{
		{"tcp", Config{MpdNetwork: "tcp", MpdHost: "localhost", MpdPort: 6600, MpdSocketPath: "/sock"}, "tcp", "localhost:6600"},
		{"tcp with empty host", Config{MpdNetwork: "tcp", MpdPort: 6601}, "tcp", ":6601"},
		{"unix", Config{MpdNetwork: "unix", MpdHost: "localhost", MpdPort: 6600, MpdSocketPath: "/sock"}, "unix", "/sock"},
		{"unknown network falls back to tcp", Config{MpdNetwork: "", MpdHost: "h", MpdPort: 1}, "tcp", "h:1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			network, address := tt.cfg.MpdNetworkAddress()
			if network != tt.wantNetwork || address != tt.wantAddress {
				t.Errorf("MpdNetworkAddress() = (%q, %q), want (%q, %q)", network, address, tt.wantNetwork, tt.wantAddress)
			}
		})
	}
}

func TestConfig_SaveLoadRoundTrip(t *testing.T) {
	// The directory doesn't exist yet: saving must create it
	file := filepath.Join(t.TempDir(), "ymuse", "config.json")

	src := newConfig()
	src.MpdNetwork = "unix"
	src.MpdPassword = "secret"
	src.MpdAutoReconnect = false
	src.QueueColumns = []ColumnSpec{{ID: MTAttrTrack, Width: 300}, {ID: MTAttrLength}}
	src.Streams = []StreamSpec{{Name: "A", URI: "http://a"}, {Name: "B", URI: "https://b"}}
	src.LibraryPath = "genres\u0001\u0002genre\u0001Jazz"
	src.MainWindowDimensions = Dimensions{X: 10, Y: 20, Width: 800, Height: 600, Maximized: true}
	src.saveFile(file)

	// The file may contain a password, so it must not be readable by others
	info, err := os.Stat(file)
	if err != nil {
		t.Fatalf("config file wasn't written: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("config file permissions = %o, want 600", perm)
	}

	dst := newConfig()
	dst.loadFile(file)
	if !reflect.DeepEqual(dst, src) {
		t.Errorf("loaded config = %+v, want %+v", dst, src)
	}
}

func TestConfig_LoadPartialKeepsDefaults(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte(`{"MpdHost": "music.local", "MaxSearchResults": 42, "UnknownSetting": true}`), 0600); err != nil {
		t.Fatal(err)
	}

	want := newConfig()
	want.MpdHost = "music.local"
	want.MaxSearchResults = 42

	got := newConfig()
	got.loadFile(file)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("loaded config = %+v, want %+v", got, want)
	}
}

func TestConfig_LoadReplacesLists(t *testing.T) {
	// Lists in the file replace the default ones rather than being merged with them
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte(`{"QueueColumns": [{"ID": 7}], "Streams": []}`), 0600); err != nil {
		t.Fatal(err)
	}
	c := newConfig()
	c.loadFile(file)
	if !reflect.DeepEqual(c.QueueColumns, []ColumnSpec{{ID: 7}}) {
		t.Errorf("QueueColumns = %+v, want [{7 0}]", c.QueueColumns)
	}
	if len(c.Streams) != 0 {
		t.Errorf("Streams = %+v, want empty", c.Streams)
	}
}

func TestConfig_LoadMissingOrBrokenFileKeepsDefaults(t *testing.T) {
	dir := t.TempDir()
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte(`{"MpdHost": "music.local", `), 0600); err != nil {
		t.Fatal(err)
	}

	for _, file := range []string{
		filepath.Join(dir, "missing.json"), // Doesn't exist
		broken,                             // Invalid JSON
		dir,                                // Not a file
	} {
		c := newConfig()
		c.loadFile(file)
		if !reflect.DeepEqual(c, newConfig()) {
			t.Errorf("loadFile(%s) changed the config to %+v", file, c)
		}
	}
}

func TestConfig_SaveFailure(t *testing.T) {
	// The parent "directory" is a file: saving must fail quietly
	parent := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(parent, nil, 0600); err != nil {
		t.Fatal(err)
	}
	newConfig().saveFile(filepath.Join(parent, "config.json"))
	if data, err := os.ReadFile(parent); err != nil || len(data) != 0 {
		t.Errorf("saveFile() touched the blocking file: %q, %v", data, err)
	}
}

func TestConfig_GetConfigFile(t *testing.T) {
	if got := filepath.Base(newConfig().getConfigFile()); got != "config.json" {
		t.Errorf("getConfigFile() = %q, want a config.json", got)
	}
	if got := filepath.Base(newConfig().getConfigDir()); got != "ymuse" {
		t.Errorf("getConfigDir() = %q, want a ymuse directory", got)
	}
}

func TestConfig_LoadTypeMismatchChangesNothing(t *testing.T) {
	// encoding/json goes on after a value of a wrong type: none of the file's values may be applied then, including
	// lists, whose backing arrays json.Unmarshal would reuse
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte(`{"MpdHost": "half", "QueueColumns": [{"ID": 1}, {"ID": 2}], "MpdPort": "6600", "MaxSearchResults": 7}`), 0600); err != nil {
		t.Fatal(err)
	}
	c := newConfig()
	c.loadFile(file)
	if want := newConfig(); !reflect.DeepEqual(c, want) {
		t.Errorf("loaded config = %+v, want the defaults %+v", c, want)
	}
}

func TestConfig_LoadNormalizes(t *testing.T) {
	def := newConfig()
	tests := []struct {
		name  string
		json  string
		check func(c *Config) bool
	}{
		{"unknown network", `{"MpdNetwork": "udp"}`, func(c *Config) bool { return c.MpdNetwork == "tcp" }},
		{"unix network kept", `{"MpdNetwork": "unix"}`, func(c *Config) bool { return c.MpdNetwork == "unix" }},
		{"port zero", `{"MpdPort": 0}`, func(c *Config) bool { return c.MpdPort == def.MpdPort }},
		{"port too large", `{"MpdPort": 70000}`, func(c *Config) bool { return c.MpdPort == def.MpdPort }},
		{"port kept", `{"MpdPort": 6601}`, func(c *Config) bool { return c.MpdPort == 6601 }},
		{"negative seek", `{"PlayerSeekDuration": -5}`, func(c *Config) bool { return c.PlayerSeekDuration == def.PlayerSeekDuration }},
		{"zero art size", `{"PlayerAlbumArtSize": 0}`, func(c *Config) bool { return c.PlayerAlbumArtSize == def.PlayerAlbumArtSize }},
		{"huge art size", `{"PlayerAlbumArtSize": 100000}`, func(c *Config) bool { return c.PlayerAlbumArtSize == def.PlayerAlbumArtSize }},
		{"art size kept", `{"PlayerAlbumArtSize": 120}`, func(c *Config) bool { return c.PlayerAlbumArtSize == 120 }},
		{"zero search results", `{"MaxSearchResults": 0}`, func(c *Config) bool { return c.MaxSearchResults == def.MaxSearchResults }},
		{"unknown sort attribute", `{"DefaultSortAttrID": 999}`, func(c *Config) bool { return c.DefaultSortAttrID == def.DefaultSortAttrID }},
		{"null columns", `{"QueueColumns": null}`, func(c *Config) bool { return reflect.DeepEqual(c.QueueColumns, def.QueueColumns) }},
		{"empty columns kept", `{"QueueColumns": []}`, func(c *Config) bool { return c.QueueColumns != nil && len(c.QueueColumns) == 0 }},
		{
			"unknown, repeated and negative-width columns",
			`{"QueueColumns": [{"ID": 999}, {"ID": 1, "Width": -10}, {"ID": -1}, {"ID": 2, "Width": 50}, {"ID": 1}]}`,
			func(c *Config) bool {
				return reflect.DeepEqual(c.QueueColumns, []ColumnSpec{{ID: 1}, {ID: 2, Width: 50}})
			},
		},
		{"null streams", `{"Streams": null}`, func(c *Config) bool { return c.Streams != nil && len(c.Streams) == 0 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(file, []byte(tt.json), 0600); err != nil {
				t.Fatal(err)
			}
			c := newConfig()
			c.loadFile(file)
			if !tt.check(c) {
				t.Errorf("loading %s gave %+v", tt.json, c)
			}
		})
	}
}

func TestConfig_SaveTightensPermissions(t *testing.T) {
	// An existing world-readable file must end up readable by the user only, as it may hold the password
	file := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(file, []byte(`{}`), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	c := newConfig()
	c.MpdPassword = "secret"
	c.saveFile(file)
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Errorf("config file permissions = %o, want 600", perm)
	}
	loaded := newConfig()
	loaded.loadFile(file)
	if loaded.MpdPassword != "secret" {
		t.Errorf("saved config wasn't loaded back: password = %q", loaded.MpdPassword)
	}
}

func TestConfig_FailedSaveKeepsOldFile(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only directory")
	}
	// The directory is read-only, so the new file can't be created: the old one must stay as it was, and no temporary
	// file may be left behind
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	old := []byte(`{"MpdHost": "old"}`)
	if err := os.WriteFile(file, old, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0700) })

	c := newConfig()
	c.MpdHost = "new"
	c.saveFile(file)
	if data, err := os.ReadFile(file); err != nil || string(data) != string(old) {
		t.Errorf("config file after a failed save = %q, %v, want %q", data, err, old)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("directory holds %d entries after a failed save, want only the config file", len(entries))
	}
}

func TestConfig_SaveLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.json")
	newConfig().saveFile(file)
	newConfig().saveFile(file)
	if entries, _ := os.ReadDir(dir); len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Errorf("directory entries after saving = %v, want only config.json", entries)
	}
}

func TestConfig_SaveFollowsSymlink(t *testing.T) {
	// A config file kept elsewhere (e.g. in a dotfiles repository) and linked to must be updated, not replaced by a
	// regular file
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "ymuse.json")
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	c := newConfig()
	c.MpdHost = "linked"
	c.saveFile(link)
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("config symlink was replaced: %v, %v", info, err)
	}
	loaded := newConfig()
	loaded.loadFile(target)
	if loaded.MpdHost != "linked" {
		t.Errorf("symlink target's MpdHost = %q, want linked", loaded.MpdHost)
	}
}
