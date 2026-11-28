#!/usr/bin/env bash
# TerraSync Server installer for Arch Linux (and Arch-based distros).
#
#   curl -fsSL https://raw.githubusercontent.com/ignazbhatta/TerraSync-Server/main/scripts/install-arch.sh | bash
#
# Environment variables:
#   TERRASYNC_VERSION=v1.0.0   install a specific tag instead of the latest
#   TERRASYNC_NO_DEPS=1        do not run pacman; only install the app
#   TERRASYNC_PREFIX=DIR       install prefix (default: ~/.local)
#
# The app itself stores config/logs in ~/.config/TerrariaSync.

set -euo pipefail

REPO="ignazbhatta/TerraSync-Server"
APP="terrariasync"
PREFIX="${TERRASYNC_PREFIX:-$HOME/.local}"
BIN_DIR="$PREFIX/bin"
SHARE_DIR="$PREFIX/share/$APP"

say()  { printf '\033[1;36m==>\033[0m %s\n' "$*"; }
warn() { printf '\033[1;33mwarning:\033[0m %s\n' "$*" >&2; }
die()  { printf '\033[1;31merror:\033[0m %s\n' "$*" >&2; exit 1; }

need() { command -v "$1" >/dev/null 2>&1; }

[ "$(uname -s)" = "Linux" ] || die "this installer is for Linux"

case "$(uname -m)" in
  x86_64|amd64)  ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) die "unsupported CPU architecture: $(uname -m) (only x86_64 and aarch64 are built)" ;;
esac

# ---------------------------------------------------------------- dependencies
SUDO=""
if [ "$(id -u)" -ne 0 ]; then
  need sudo && SUDO="sudo"
fi

if [ "${TERRASYNC_NO_DEPS:-0}" != "1" ]; then
  if need pacman; then
    say "Installing dependencies with pacman (rclone, xdg-utils, zenity)..."
    $SUDO pacman -S --needed --noconfirm rclone xdg-utils zenity || \
      warn "some optional packages could not be installed; continuing"

    if ! need wine || ! need winetricks; then
      say "Installing Wine and winetricks (to host TerrariaServer.exe)..."
      if ! $SUDO pacman -S --needed --noconfirm wine winetricks; then
        warn "Wine could not be installed."
        warn "Enable the [multilib] repository in /etc/pacman.conf and run:"
        warn "  sudo pacman -Syu && sudo pacman -S wine winetricks"
        warn "You can still use the app for sync, or point it at a native server binary."
      fi
    fi
  else
    warn "pacman not found; skipping dependencies (install rclone and wine yourself)"
  fi
else
  say "Skipping dependencies (TERRASYNC_NO_DEPS=1)"
fi

for tool in curl tar; do
  need "$tool" || die "'$tool' is required but was not found"
done

# ---------------------------------------------------------------- download
tag="${TERRASYNC_VERSION:-}"
if [ -z "$tag" ]; then
  say "Finding the latest release..."
  tag=$(curl -fsSL "https://api.github.com/repos/$REPO/releases/latest" 2>/dev/null \
        | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' \
        | head -n1 || true)
fi
if [ -z "$tag" ]; then
  # GitHub's API is rate-limited for anonymous users; the redirect still works.
  tag=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" 2>/dev/null \
        | sed 's#.*/tag/##' || true)
fi
[ -n "$tag" ] || die "could not determine the latest release. Set TERRASYNC_VERSION=vX.Y.Z or see https://github.com/$REPO/releases"

asset="$APP-linux-$ARCH.tar.gz"
url="https://github.com/$REPO/releases/download/$tag/$asset"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

say "Downloading $asset ($tag)..."
curl -fL --retry 3 --progress-bar -o "$tmp/$asset" "$url" \
  || die "download failed: $url"

tar -xzf "$tmp/$asset" -C "$tmp"
[ -f "$tmp/$APP" ] || die "the archive did not contain '$APP'"

# ---------------------------------------------------------------- install
say "Installing to $BIN_DIR/$APP..."
mkdir -p "$BIN_DIR" "$SHARE_DIR"
install -m 0755 "$tmp/$APP" "$BIN_DIR/$APP.new"
mv -f "$BIN_DIR/$APP.new" "$BIN_DIR/$APP"
[ -f "$tmp/README.md" ] && install -m 0644 "$tmp/README.md" "$SHARE_DIR/README.md" || true
[ -f "$tmp/LICENSE" ]   && install -m 0644 "$tmp/LICENSE"   "$SHARE_DIR/LICENSE" || true

mkdir -p "$PREFIX/share/applications"
cat > "$PREFIX/share/applications/$APP.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=TerraSync Server
Comment=Shared Terraria world server
Exec=$BIN_DIR/$APP
Icon=applications-games
Terminal=false
Categories=Game;
Keywords=terraria;server;
EOF
need update-desktop-database && update-desktop-database "$PREFIX/share/applications" >/dev/null 2>&1 || true

# ---------------------------------------------------------------- done
echo
say "Installed $tag."
echo
echo "  Start it:   $BIN_DIR/$APP"
echo "  Then open:  http://127.0.0.1:8720"
echo
echo "  First run: Settings -> check TerrariaServer.exe and the world folder,"
echo "  connect Google Drive (rclone), then press Start server."
echo

case ":$PATH:" in
  *":$BIN_DIR:"*) ;;
  *)
    warn "$BIN_DIR is not in your PATH. Add this to ~/.bashrc or ~/.zshrc:"
    echo "    export PATH=\"$BIN_DIR:\$PATH\""
    ;;
esac

if ! need wine; then
  echo
  warn "Wine is missing, so a Windows TerrariaServer.exe cannot run yet."
  echo "      Enable [multilib], then: sudo pacman -S wine winetricks"
else
  echo "  If TerrariaServer.exe does not start, install the .NET runtime once:"
  echo "      winetricks dotnet48"
  echo
fi
