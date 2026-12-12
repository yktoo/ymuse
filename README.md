[![Latest release](https://img.shields.io/github/v/release/yktoo/ymuse.svg)](https://github.com/yktoo/ymuse/releases/latest)
[![Releases](https://img.shields.io/github/downloads/yktoo/ymuse/total.svg)](https://github.com/yktoo/ymuse/releases)
[![License](https://img.shields.io/github/license/yktoo/ymuse.svg)](LICENSE)
[![Go](https://github.com/yktoo/ymuse/actions/workflows/go.yml/badge.svg)](https://github.com/yktoo/ymuse/actions/workflows/go.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/yktoo/ymuse)](https://goreportcard.com/report/github.com/yktoo/ymuse)

# ![Ymuse icon](resources/icons/hicolor/32x32/apps/com.yktoo.ymuse.png) Ymuse

**Ymuse** is an easy, functional, and snappy GTK front-end (client) for [Music Player Daemon](https://www.musicpd.org/) written in Go. It supports both light and dark desktop themes.

[![Ymuse screenshot](https://res.cloudinary.com/yktoo/image/upload/blog/e6ecokfftenpwlwswon1.png)](https://res.cloudinary.com/yktoo/image/upload/blog/e6ecokfftenpwlwswon1.png)

It supports library browsing and search, playlists, streams etc.

[![Ymuse Library screenshot](https://res.cloudinary.com/yktoo/image/upload/t_s320/blog/wqud8spomcmuduvgar9d.png)](https://res.cloudinary.com/yktoo/image/upload/blog/wqud8spomcmuduvgar9d.png)
[![Ymuse Streams screenshot](https://res.cloudinary.com/yktoo/image/upload/t_s320/blog/pnwj9nlucfuobw0vcv0l.png)](https://res.cloudinary.com/yktoo/image/upload/blog/pnwj9nlucfuobw0vcv0l.png)

Watch Ymuse feature tour video:

[![Feature tour video](https://img.youtube.com/vi/h0g2gk5DM8s/0.jpg)](https://www.youtube.com/watch?v=h0g2gk5DM8s)

## Installing

* If your distribution supports [snap packages](https://snapcraft.io/ymuse): `sudo snap install ymuse`
* Ubuntu (as of 23.04) or Debian (as of 12 Bookworm): `sudo apt install ymuse`
* A flatpak is available in the [Flathub repository](https://flathub.org/apps/com.yktoo.ymuse).
* Otherwise, you can use a binary package from the [Releases](https://github.com/yktoo/ymuse/releases) section.

## Supported MPD versions

Ymuse needs **MPD 0.21.2** or newer for all its main functions; **0.22** or newer is recommended. It also connects to older versions, but with limitations:

| MPD version | What it's needed for                    | On older versions                                              |
|-------------|-----------------------------------------|----------------------------------------------------------------|
| 0.22        | Embedded album art                      | Only album art from cover files is shown                       |
| 0.22        | `Work`, `Conductor` and `Grouping` tags | The corresponding queue columns stay empty                     |
| **0.21.2**  | Library search                          | Search doesn't work                                            |
| 0.21        | Album art from cover files              | No album art                                                   |
| 0.20        | Track duration                          | Track lengths, queue total and the seek bar length are missing |
| 0.17        | Seeking in the current track            | Seeking doesn't work                                           |

Ymuse logs a warning when it connects to an MPD with a protocol version below 0.21.

## Building from source

### Requirements

* Go 1.27+
* GTK 3.24+

### Getting started

1. [Install Go](https://go.dev/doc/install)
2. Make sure you have the following build dependencies installed (Debian/Ubuntu package names):
   * `build-essential`
   * `libgtk-3-dev`
   * `libgdk-pixbuf-2.0-dev`
   * `libglib2.0-dev`
   * `gettext`
3. Clone the source and compile:
   ```bash
   git clone https://github.com/yktoo/ymuse.git
   cd ymuse
   go generate
   go build
   ```
   This will create the application executable `ymuse` in the project root directory, which you can run straight away.
4. Copy over the icons and localisations:
   ```bash
   sudo cp -r resources/icons/* /usr/share/icons/
   sudo cp -r resources/i18n/generated/* /usr/share/locale/
   sudo update-icon-caches /usr/share/icons/hicolor/*
   ```

## Packaging

### DEB and RPM

Requires `goreleaser` installed.

```bash
goreleaser release --clean --skip=publish [--snapshot]
```

### Flatpak

The Flatpak manifest, `com.yktoo.ymuse.yml`, lives in the [Flathub repository](https://github.com/flathub/com.yktoo.ymuse).

1. Install `flatpak` and `flatpak-builder`
2. `flatpak remote-add --if-not-exists flathub https://flathub.org/repo/flathub.flatpakrepo`
3. `git clone https://github.com/flathub/com.yktoo.ymuse.git`
4. `flatpak-builder dist com.yktoo.ymuse/com.yktoo.ymuse.yml --force-clean --install-deps-from=flathub --repo=/path/to/repository`
5. Optional: make a `.flatpak` bundle:
   `flatpak build-bundle /path/to/repository ymuse.flatpak com.yktoo.ymuse`

### Snap

Install `snapcraft` (version 9.2 or later) and LXD, which it builds the snap in, then run it:

```bash
sudo snap install snapcraft --classic
sudo snap install lxd
sudo lxd init --auto
snapcraft clean # Optional, when rebuilding the snap
snapcraft pack
```

Your user needs to be a member of the `lxd` group to use LXD without `sudo`.

If Docker is installed on the same machine, its firewall rules block network access from LXD containers, and the build fails with *"A network related operation failed in a context of no network access"*. Allow LXD bridge traffic (this doesn't persist across reboots):

```bash
sudo iptables -I DOCKER-USER -i lxdbr0 -j ACCEPT
sudo iptables -I DOCKER-USER -o lxdbr0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT
```

The failed attempt leaves a half-initialised base instance behind (the next build then complains about *"Incompatible base detected"*), so delete it before retrying:

```bash
lxc --project snapcraft list
lxc --project snapcraft delete --force <base-instance-snapcraft-buildd-...>
```

## License

See [LICENSE](LICENSE).

## Credits

* Icon artwork: [Jeppe Zapp](https://github.com/mrzapp)
* [gotk3](https://github.com/gotk3/gotk3)
* [gompd](https://github.com/fhs/gompd) by Fazlul Shahriar et al., forked into `internal/mpd` (MIT license)
* [godbus](https://github.com/godbus/dbus)
* [go-logging](https://github.com/op/go-logging) by Örjan Fors
* [goreleaser](https://goreleaser.com/) by Carlos Alexandro Becker et al.

## TODO

* Automated UI testing.
* Drag’n’drop of multiple tracks in the play queue.
* More settings.
* Multiple MPD connections support.
