# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Ground rules

- Never run `git commit`. When work is done, propose a commit message for the user to use instead. The message must not include any Claude tags or annotations (no `Co-Authored-By: Claude…`, `Claude-Session:` or "Generated with Claude Code" lines).

## Project

Ymuse is a GTK3 desktop client for Music Player Daemon (MPD), written in Go using `gotk3` (GTK bindings, cgo), `internal/mpd` (MPD protocol client, forked from `gompd`), `godbus` (XDG settings portal) and `op/go-logging`.

Build dependencies (Debian/Ubuntu): `libgtk-3-dev libgdk-pixbuf-2.0-dev libglib2.0-dev gettext`. Builds are slow the first time because gotk3 is cgo-heavy.

## Commands

```bash
go generate                 # compiles resources/i18n/*.po -> resources/i18n/generated/<lang>/LC_MESSAGES/ymuse.mo (needs msgfmt)
go build                    # produces ./ymuse in the repo root
./ymuse -v                  # run with INFO logging; -vv for DEBUG

go test ./...               # all tests
go test ./internal/util -run TestFormatSeconds   # single test
YMUSE_REAL_MPD=1 go test ./internal/mpd -run TestContract   # contract tests against a real mpd too (YMUSE_MPD_BIN overrides the binary)
gofmt -l .                  # CI fails if this prints anything

resources/scripts/update-pot   # refresh resources/i18n/ymuse.pot from .glade files (xgettext --join-existing)
goreleaser release --clean --skip=publish --snapshot   # local DEB/RPM build
```

Tests in `internal/player` and `internal/util` call `gtk.Init` and need a display; headless, run them under `xvfb-run -a go test ./...`, as CI does. (With `WAYLAND_DISPLAY` unset, GDK still finds `$XDG_RUNTIME_DIR/wayland-0`, so on a desktop they pass without either variable.)

CI (`.github/workflows/go.yml`) runs on pushes to `dev` (the main branch) and `v*` tags, and on pull requests to `dev`: `go generate`, gofmt check, `go vet`, `go test -race -shuffle=on` with a coverage table in the job summary, `govulncheck`, then (pushes only) goreleaser + snap build; tags publish a release and a stable snap, `dev` publishes an edge snap. `.github/workflows/fuzz.yml` runs every `Fuzz*` target for 60 s weekly (or on demand, with a chosen time) and uploads failing inputs: commit them under the package's `testdata/fuzz/` to keep them as regression cases.

## Architecture

- `ymuse.go` — entry point: initialises gettext (`glib.InitI18n`), logging level from flags, creates the `gtk.Application` and on `activate` builds `player.MainWindow`. `version`/`commit`/`date` are injected by goreleaser ldflags.
- `internal/config` — singleton `config.GetConfig()` (lazy-loaded JSON at `$XDG_CONFIG_HOME/ymuse/config.json`, defaults in `newConfig()`); `model.go` defines the MPD track attribute table (`MpdTrackAttributes`, `MTAttr*` IDs) driving queue columns, sorting and search, plus the queue list-store column indices.
- `internal/mpd` — MPD protocol client, forked from `github.com/fhs/gompd/v2` v2.3.0 (MIT, keep its `LICENSE`/headers) and maintained here. Connect via `mpd.Dialer{Password, IOTimeout}.Dial(ctx, …)` / `.Watch(ctx, …)`: `ctx` bounds the handshake; `IOTimeout` is a per-read/write inactivity timeout (watcher reads are exempt, as `idle` blocks). Any I/O or protocol error makes a `Client` permanently unusable (`Client.Err()`); MPD `ACK` errors don't. A key MPD sends several times in one entry (a multi-valued tag such as two `Artist` lines) is joined with `"; "` in `Attrs`, skipping duplicate values. `Watcher.Close()` never blocks on MPD.
  - `internal/mpd/mpdtest` — the single fake MPD server for all tests (`mpdtest.New(t, opts...)` on a random port): emulates library/queue/playlists/idle, with `Silent()`, `Password()`, `WriteDelay()`, `MaxConnections()`, `Forbid()` options and `Stall`/`Unstall`/`Kill`/`Restart`/`Notify`/`IdleCount`/`Accepts` for failure scenarios; `Library(songs...)` replaces its generated library, `PlaylistFile(uri, songs...)` adds a playlist file to the music directory, and `Commands()` returns the request lines received (used to check each client wrapper's exact protocol line in `wrappers_test.go`). It also has `Eventually` (poll a condition) and `Within` (bound a call) for tests in any package. In `internal/mpd`, `newClient(t, opts...)` returns a client and its own fake server, and `dial`/`watch` connect more clients or watchers to it. Don't write ad-hoc fake servers; extend this one.
  - `internal/mpd/contract_test.go` — `TestContract` runs the same cases against the fake and, with `YMUSE_REAL_MPD=1` (set in CI), a real `mpd` serving generated FLAC files with awkward tags. A case the fake can't serve yet names the gap in `fakeGap` and is skipped against the fake only; when extending `mpdtest`, clear the gap so the case runs on both.
- `internal/util` — pure helpers (`util.go`, unit-tested) and GTK widget/dialog helpers (`ui-util.go`).
- `internal/player` — all the UI and MPD logic:
  - **UI definitions live in Glade files** under `internal/player/glade/`, embedded via `//go:embed` in `resources.go`. A window/dialog struct declares exported fields whose **names must match Glade object IDs**; `Builder.BindWidgets` (reflection, `builder.go`) fills them by name and type. Signal handlers are wired by name with `builder.ConnectSignals(x.signalHandlers())`, each window's handler map; `TestGladeBindings` checks every Glade file against its struct and handler map. Adding a widget = add it in Glade with an ID + add a same-named exported pointer field.
  - `main-window.go` — the big `MainWindow` (queue, library, streams, player bar, actions/shortcuts, theme handling). Other dialogs: `prefs.go`, `outputs.go`, `mpd-info.go`, plus the shortcuts window.
  - `connector.go` — `Connector` owns the `mpd.Client` and runs background goroutines: a connect/heartbeat loop and an MPD `idle` watcher. It reports via callbacks (`onStatusChange`, `onHeartbeat`, `onSubsystemChange(subsystem)`). Use `connector.IfConnected(func(client))` for MPD calls; it holds the client mutex. MPD calls are bounded by `mpdSilenceTimeout` (per read/write), dialing by `mpdConnectTimeout`.
  - `libpath.go` — library browsing model: `LibraryPath` is a stack of `LibraryPathElement`s (filesystem, genres/artists/albums, playlists, search, …). Elements marshal to strings (fields escaped with `\u0003`, so values may contain the `\u0001`/`\u0002` separators) so the current path is persisted in config (`LibraryPath`) and converted to MPD filters via `AsFilter()`.

### Threading rule

GTK must only be touched on the main loop. Anything arriving from a goroutine (connector callbacks, DBus signal watcher, timers) must hop to the UI via `glib.IdleAdd(...)` — see `onConnectorSubsystemChange`, which maps MPD subsystems (`player`, `playlist`, `mixer`, `options`, `database`, `stored_playlist`, …) to the corresponding `update*` methods. Callbacks are ignored until the window is mapped (`w.mapped`). The same goes for gotk3's GC finalizers: `main` calls `util.FinalizeOnMainLoop()` so they unref GObjects on the main loop rather than in the finalizer goroutine (off-thread unrefs crashed GTK, issue #63; `TestFinalizeOnMainLoop` reproduces it).

### Theme

Light/dark variant follows the XDG Settings portal (`org.freedesktop.appearance color-scheme`) over DBus: `isSystemDarkMode`, `updateThemeSetting`, `watchThemeChanges` in `main-window.go`.

### i18n

User-visible strings in Go go through `glib.Local(...)`; Glade strings are marked translatable in the `.glade` files. Translations are `resources/i18n/*.po`; the compiled `generated/` directory is build output from `go generate`. `update-pot` extracts Glade strings only, so a new Go string must be added to `ymuse.pot` (and the `.po` files) by hand, keeping them sorted by msgid; `TestI18n_GoStringsInPot` (`i18n_test.go`) fails on any `glib.Local` string missing from the template, and `TestI18n_Translations` fails on `.po` messages the template lacks and logs what each translation is missing.
