# TerraSync Server

A tiny self-hosted companion for a dedicated **Terraria** server. It keeps one
world in sync between PCs through a cloud folder, and starts, stops and backs up
the server for you from a local web page.

Built for the simplest possible setup: two people, one world, no paid host.

- **Windows** — double-click `TerrariaSync.exe`; it opens `http://127.0.0.1:8720`.
- **Arch Linux** — one command installs the binary, `rclone`, Wine and a desktop
  entry; the app hosts the vanilla Windows server through Wine.

## Features

- **Start** — compares the cloud manifest with the local world, downloads or
  uploads if needed, then launches the Terraria server.
- **Stop** — sends `save`, waits for the save to finish, sends `exit`, waits for
  the process to exit, then uploads a new version if the world hash changed.
- **Versioning** — a monotonic version number plus SHA-256/MD5 of every world
  file. `current/` is replaced in place; every Nth version and every manual
  backup is kept under `backups/`.
- **Safety** — the manifest is written *last* (commit point), downloads are
  checksum-verified before touching the live world, and the previous local world
  is copied to `local-backups/` first. Nothing is silently deleted.
- **Web UI** — start/stop, online players, join address (ZeroTier/Tailscale or
  LAN), version history, backups and restore, live log, settings with a native
  file picker, and a first-run wizard.
- **Cloud backends** — Google Drive (or anything else) via `rclone`, or a plain
  local/network folder for testing.
- **Backups** — automatic every N versions, plus manual "Backup now".
- **Progress** — upload/download percentage, speed and ETA in the UI.
- **Time** — displayed in Kathmandu time (NPT), regardless of host timezone.

## Requirements

| | |
|---|---|
| OS | Windows 10 1809+ / Windows 11, or Arch Linux (x86_64 / aarch64) |
| Server | `TerrariaServer.exe` (Steam/GOG copy) or a native Linux server binary |
| Cloud | `rclone` with a remote, or a local folder |
| Network | ZeroTier/Tailscale, a VPN, or a forwarded port |
| Wine (Linux, only for `.exe`) | `wine` + multilib repo, and `winetricks dotnet48` once |

> **Journey mode note.** TShock does not support Journey mode, so this project
> does not use it. On Linux the *vanilla Windows* `TerrariaServer.exe` is run
> under Wine, and paths are translated to Wine's `Z:\` drive automatically.

## Install

### Windows

Download from [Releases](https://github.com/ignazbhatta/TerraSync-Server/releases):

- `TerraSync-windows-amd64.zip` — the app plus `rclone`; unzip and run
  `TerrariaSync.exe`. Best if you already have rclone/Drive set up.
- `TerrariaSync-Setup.exe` — a single setup program. It installs the app,
  downloads nothing, and asks **you** to sign in to **your own** Google Drive
  (no credentials are baked in). It also does **not** join a ZeroTier network:
  install ZeroTier yourself and join the same network on both PCs, or use
  Tailscale / a forwarded port.

Put `rclone.exe` next to `TerrariaSync.exe` (or install rclone system-wide).
On first run, open **Settings**, check the server/world paths, connect Drive,
then press **Start server**.

If Windows Firewall asks about `TerrariaServer.exe`, click **Allow** (private
networks). For a manual rule, in an Administrator prompt:

```bat
netsh advfirewall firewall add rule name="Terraria Server" dir=in action=allow program="C:\path\to\TerrariaServer.exe" enable=yes profile=private
```

### Arch Linux

One line:

```bash
curl -fsSL https://raw.githubusercontent.com/ignazbhatta/TerraSync-Server/main/scripts/install-arch.sh | bash
```

Then run:

```bash
terrariasync
```

The installer:

1. installs missing dependencies with `pacman` (`rclone`, `wine`, `zenity`,
   `xdg-utils`; Wine needs the **multilib** repo enabled),
2. downloads the latest release for your architecture,
3. installs to `~/.local/bin/terrariasync` and adds a desktop entry,
4. prints the next steps (pick `TerrariaServer.exe`, choose the world, sign in
   to Drive).

Useful environment variables (for the `curl | bash` form):

| Variable | Meaning |
|---|---|
| `TERRASYNC_VERSION=v1.0.0` | install a specific tag instead of the latest |
| `TERRASYNC_NO_DEPS=1` | skip `pacman` and only install the app |
| `TERRASYNC_PREFIX=$HOME/.local` | install prefix (`bin/`, `share/`) |

#### Wine and .NET

Terraria 1.4.5 is a .NET Framework 4.x application. On a fresh Wine prefix,
install the runtime once (this downloads Microsoft's installer):

```bash
sudo pacman -S winetricks
winetricks dotnet48
```

Then choose `TerrariaServer.exe` in **Settings** and press **Start server**.
If you already play Terraria through Steam/Proton, that prefix already has the
runtime the game needs.

Uninstall: `rm ~/.local/bin/terrariasync ~/.local/share/applications/terrariasync.desktop`
and `rm -r ~/.config/TerrariaSync`.

#### Arch package (manual)

`packaging/aur/PKGBUILD` builds the same binary from source with `makepkg`.
It is not published to the AUR.

## Configuration

The app stores config, state, logs and local safety copies in:

- Windows: `%LOCALAPPDATA%\TerrariaSync`
- Linux: `~/.config/TerrariaSync` (or `$XDG_CONFIG_HOME/TerrariaSync`)
- Override: `TERRASYNC_DATA_DIR=/some/path`

Everything else (server path, world folder, world name, port, password, MOTD,
cloud remote, backup interval) is edited in **Settings** in the web UI.

### Connecting Google Drive

1. Install `rclone` and run `rclone config` (the app can open a terminal for
   you with **Set up Google Drive**).
2. Create a remote named `gdrive` of type `drive`.
3. Set the cloud remote in Settings to `gdrive:TerrariaSync`.

The app creates the `TerrariaSync` folder on first upload.

## Cloud layout

```
manifest.json                  version, hashes, history, backups index  (commit point)
current/<World>.wld            live world, overwritten per version
backups/v0010_<utc>/           automatic (every N versions)
backups/manual_<utc>_<label>/  manual
lock.json                      advisory "who is hosting", heartbeat every 60 s
```

## Conflict policy

You always play together, so the app does not ask questions. If the cloud moved
*and* this PC has unsynced changes, it keeps this PC's world, uploads it as the
next version, and saves the cloud copy to `local-backups/` first.

## Security

- `rclone.conf` contains OAuth tokens. It is **git-ignored** and must never be
  committed or attached to a release.
- Release installers contain **no credentials**. Each person signs in to their
  own Google Drive.
- `installer/assets/` is generated at build time and ignored; only
  `placeholder.txt` is tracked.
- The app listens on `127.0.0.1` by default. Do not expose the web UI to the
  internet without putting authentication in front of it.

## Build from source

Requires Go 1.27+.

```bash
# Windows (GUI build, no console window)
go build -trimpath -ldflags "-s -w -H windowsgui" -o dist/TerrariaSync.exe .

# Linux
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o terrariasync .

# Cross-compile for Linux from Windows/macOS
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o terrariasync .
```

Windows setup exe (embeds the app, rclone and optionally a Drive login):

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\build-installer.ps1 -AllowNoCloud
```

`-AllowNoCloud` builds a generic installer that asks the user to sign in. Without
it, the script copies the Drive login from `%APPDATA%\rclone\rclone.conf` into the
installer — keep that build private.

## Test

```powershell
$env:TERRARIA_SERVER_EXE = "C:\path\to\TerrariaServer.exe"
$env:TERRARIA_WORLD      = "C:\path\to\World.wld"
powershell -NoProfile -ExecutionPolicy Bypass -File .\test\e2e.ps1
```

Runs two app instances against one local cloud folder: init → play → stop →
second PC syncs down → play → stop → manual backup → restore → auto backup.

## Layout

```
main.go             entry point, single-instance web server
app.go              state machine, sync logic, backups, lock, status
server.go           server process control + log parsing
console_windows.go  ConPTY console (Windows)
console_unix.go     pty console + Wine command building (Linux/macOS)
platform_windows.go desktop, detection, rclone setup (Windows)
platform_unix.go    xdg-open, zenity/kdialog, Steam/Proton detection (Unix)
cloud.go            CloudStore: rclone backend + local-folder backend
manifest.go         manifest / version / backup types
hash.go             SHA-256 + MD5 per file, aggregate hash
config.go           config, defaults, Wine path mapping
logstore.go         ring buffer + daily log file
web.go              HTTP API, folder picker, embedded assets
web/                index.html, style.css, app.js (no build step)
installer/          Windows setup exe (embeds app, rclone, optional login)
scripts/            build.ps1, build-installer.ps1, install-arch.sh
packaging/          AUR PKGBUILD + desktop entry
test/e2e.ps1        two-PC end-to-end test against a local cloud folder
.github/workflows/  CI + tagged releases
```

## License

MIT — see [LICENSE](LICENSE).
