#!/usr/bin/env bash
# Installs iCast and everything it needs on macOS or Linux.
#
#   ./install.sh               install from an extracted release folder, or download it
#   curl -fsSL https://raw.githubusercontent.com/BorisagarRushabh/iCast/main/install.sh | bash
#
# Options:
#   --stock       also install what non-jailbroken devices need (ffmpeg, and Python with
#                 the iOS 27 helper package in a private virtual environment)
#   --dest DIR    install folder (default: ~/Library/Application Support/iCast on macOS,
#                 ~/.local/share/icast on Linux)
#   --bin DIR     where to link the `icast` command (default: ~/.local/bin)
#   --uninstall   remove iCast, its runtime and the links it created
#   --no-system-packages   never call the package manager (sudo)
#
# System packages (the Apple device daemon and ffmpeg on Linux) are installed with sudo
# through the distribution's package manager; the script says so before it asks.
set -euo pipefail

# GitHub repository and release that publish the iCast archives (ICAST_REPO and
# ICAST_VERSION override them).
REPO="${ICAST_REPO:-BorisagarRushabh/iCast}"
VERSION="${ICAST_VERSION:-1.0.0}"
STOCK=0 UNINSTALL=0 NOSYS=0 DEST="" BIN="$HOME/.local/bin"
while [ $# -gt 0 ]; do
  case "$1" in
    --stock) STOCK=1 ;;
    --uninstall) UNINSTALL=1 ;;
    --no-system-packages) NOSYS=1 ;;
    --dest) DEST="$2"; shift ;;
    --bin) BIN="$2"; shift ;;
    -h|--help) sed -n '2,18p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 64 ;;
  esac
  shift
done

step() { printf '\033[36m==> %s\033[0m\n' "$*"; }
note() { printf '    %s\n' "$*"; }
warn() { printf '\033[33m    %s\033[0m\n' "$*"; }
die()  { printf '\033[31merror: %s\033[0m\n' "$*" >&2; exit 1; }
have() { command -v "$1" >/dev/null 2>&1; }

OS="$(uname -s)" ARCH="$(uname -m)"
case "$OS" in
  Darwin) PLATFORM=macos; [ -n "$DEST" ] || DEST="$HOME/Library/Application Support/iCast" ;;
  Linux)  PLATFORM=linux; [ -n "$DEST" ] || DEST="${XDG_DATA_HOME:-$HOME/.local/share}/icast" ;;
  *) die "unsupported system: $OS (use install.ps1 on Windows)" ;;
esac
case "$ARCH" in
  x86_64|amd64) ARCH=x64 ;;
  arm64|aarch64) ARCH=arm64 ;;
  *) die "unsupported processor: $ARCH" ;;
esac

# Viewer runtime builds: pinned upstream releases, verified by SHA-256 before use.
RT_BASE="https://github.com/Genymobile/scrcpy/releases/download/v4.1"
RT_URL="" RT_SHA=""
case "$PLATFORM-$ARCH" in
  linux-x64)    RT_URL="$RT_BASE/scrcpy-linux-x86_64-v4.1.tar.gz";  RT_SHA=ad56ae8bfeedf41e824945c11dbf55fcb092b3e615b9b486f48a50e30d389635 ;;
  macos-arm64)  RT_URL="$RT_BASE/scrcpy-macos-aarch64-v4.1.tar.gz"; RT_SHA=20fd47c9014dd5e0fa77091f3cb7adbda8445a360c4584aeaa0150b5b3988ff3 ;;
  macos-x64)    RT_URL="$RT_BASE/scrcpy-macos-x86_64-v4.1.tar.gz";  RT_SHA=ee2a7223bc8dbdc4f482db1134bcf441178dafb833492b71ca4c22090c58ce72 ;;
esac

APP="$HOME/Applications/iCast.app"
DESKTOP="${XDG_DATA_HOME:-$HOME/.local/share}/applications/icast.desktop"

if [ "$UNINSTALL" = 1 ]; then
  step "Removing iCast from $DEST"
  rm -rf "$DEST" "$APP" "$DESKTOP"
  [ -f "$BIN/icast" ] && grep -q ICAST_HOME "$BIN/icast" 2>/dev/null && rm -f "$BIN/icast"
  step "Done. (System packages and ffmpeg were left installed.)"
  exit 0
fi

sha256() { if have sha256sum; then sha256sum "$1" | cut -d' ' -f1; else shasum -a 256 "$1" | cut -d' ' -f1; fi; }
fetch() { if have curl; then curl -fsSL -o "$2" "$1"; else wget -qO "$2" "$1"; fi; }
as_root() { if [ "$(id -u)" = 0 ]; then "$@"; else sudo "$@"; fi; }

# Installs a distribution package by name, trying each package manager in turn.
pkg_install() {
  if [ "$NOSYS" = 1 ]; then warn "skipping system package(s): $*"; return 1; fi
  if have apt-get; then as_root apt-get update -qq && as_root apt-get install -y "$@"
  elif have dnf; then as_root dnf install -y "$@"
  elif have pacman; then as_root pacman -S --needed --noconfirm "$@"
  elif have zypper; then as_root zypper --non-interactive install "$@"
  else return 1; fi
}

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT
mkdir -p "$DEST" "$BIN"

# ------------------------------------------------------------------ iCast itself
step "Installing iCast"
HERE="$(cd "$(dirname "${BASH_SOURCE[0]:-$0}")" 2>/dev/null && pwd || true)"
if [ -n "$HERE" ] && [ -x "$HERE/icast" ]; then
  SRC="$HERE"; note "from $SRC"
else
  case "$REPO" in OWNER/*) die "no release location set; run from an extracted release folder, or set ICAST_REPO=owner/name" ;; esac
  ASSET="iCast-$PLATFORM-$ARCH.tar.gz"
  BASE="https://github.com/$REPO/releases/download/v$VERSION"
  note "downloading $BASE/$ASSET"
  fetch "$BASE/$ASSET" "$TMP/icast.tgz" || die "could not download $BASE/$ASSET"
  fetch "$BASE/SHA256SUMS.txt" "$TMP/sums" || die "could not download the release checksums"
  WANT="$(awk -v a="$ASSET" '$2 == a { print $1 }' "$TMP/sums")"
  [ -n "$WANT" ] && [ "$(sha256 "$TMP/icast.tgz")" = "$WANT" ] || die "checksum mismatch for $ASSET; not installing it"
  note "checksum verified"
  mkdir -p "$TMP/icast" && tar xzf "$TMP/icast.tgz" -C "$TMP/icast"
  SRC="$(dirname "$(find "$TMP/icast" -type f -name icast | head -n1)")"
  [ -x "$SRC/icast" ] || die "the release archive does not contain icast"
fi
for f in icast icast.png README.md LICENSE; do
  [ -e "$SRC/$f" ] && cp -f "$SRC/$f" "$DEST/"
done
chmod +x "$DEST/icast"
# A small launcher that tells iCast where it is installed. iCast reads its runtime and
# settings only from there.
qdest="$(printf '%s' "$DEST" | sed "s/'/'\\\\''/g")"
rm -f "$BIN/icast"
printf "#!/bin/sh\nICAST_HOME='%s' exec '%s/icast' \"\$@\"\n" "$qdest" "$qdest" > "$BIN/icast"
chmod 755 "$BIN/icast"

# ------------------------------------------------------------------ viewer runtime
step "Installing the viewer runtime"
RT="$DEST/runtime"
if [ -x "$RT/icast-viewer" ] && [ -n "$RT_SHA" ] && [ "$(cat "$RT/.sha256" 2>/dev/null)" = "$RT_SHA" ]; then
  note "already installed"
elif [ -n "$RT_URL" ]; then
  fetch "$RT_URL" "$TMP/rt.tgz" || die "could not download the viewer runtime"
  [ "$(sha256 "$TMP/rt.tgz")" = "$RT_SHA" ] || die "viewer runtime checksum mismatch; not installing it"
  note "checksum verified"
  mkdir -p "$TMP/rt" && tar xzf "$TMP/rt.tgz" -C "$TMP/rt"
  ROOT="$(dirname "$(find "$TMP/rt" -type f -name LICENSE | head -n1)")"
  rm -rf "$RT" && mkdir -p "$RT"
  cp -R "$ROOT"/. "$RT"/
  # iCast talks to the device itself, so the runtime's own device tool is not needed.
  rm -f "$RT/adb" "$RT"/*.1
  for exe in "$RT"/*; do
    if [ -f "$exe" ] && [ -x "$exe" ]; then mv "$exe" "$RT/icast-viewer"; break; fi
  done
  # Window icon: the runtime reads its PNG icons from its own folder.
  if [ -f "$DEST/icast.png" ]; then
    for png in "$RT"/*.png; do cp -f "$DEST/icast.png" "$png"; done
  fi
  printf '%s' "$RT_SHA" > "$RT/.sha256"
else
  # No prebuilt runtime for this platform (Linux on ARM): use the distribution's package.
  note "no prebuilt runtime for $PLATFORM-$ARCH; using the distribution package"
  have scrcpy || pkg_install scrcpy || die "install the viewer runtime package for your distribution and run this again"
  mkdir -p "$RT"
  ln -sf "$(command -v scrcpy)" "$RT/icast-viewer"
fi

# ------------------------------------------------------------------ Apple device daemon
step "Checking the Apple device daemon"
if [ "$PLATFORM" = macos ]; then
  note "built into macOS"
elif [ -S /var/run/usbmuxd ] || have usbmuxd; then
  note "present"
else
  note "installing usbmuxd (needs sudo)"
  pkg_install usbmuxd || warn "could not install usbmuxd; install it with your package manager"
fi

# ------------------------------------------------------------------ stock-device extras
if [ "$STOCK" = 1 ]; then
  step "Installing components for devices that are not jailbroken"
  if have ffmpeg; then note "ffmpeg: present"
  elif [ "$PLATFORM" = macos ] && have brew; then brew install ffmpeg
  elif [ "$PLATFORM" = linux ]; then pkg_install ffmpeg || warn "ffmpeg: could not install it"
  else warn "ffmpeg: install it (for example with Homebrew) and make sure it is on PATH"
  fi

  PY=""
  for c in python3.13 python3.14 python3; do
    if have "$c" && "$c" -c 'import sys; sys.exit(sys.version_info < (3, 13))' 2>/dev/null; then PY="$c"; break; fi
  done
  if [ -z "$PY" ]; then
    if [ "$PLATFORM" = macos ] && have brew; then brew install python@3.13 && PY=python3.13
    elif [ "$PLATFORM" = linux ]; then pkg_install python3.13 python3.13-venv 2>/dev/null && PY=python3.13 || true
    fi
  fi
  if [ -n "$PY" ]; then
    note "Python: $($PY --version)"
    "$PY" -m venv "$DEST/venv"
    "$DEST/venv/bin/pip" install --quiet --disable-pip-version-check 'pymobiledevice3==11.78.1'
    printf '%s\n' "$DEST/venv/bin/python" -m pymobiledevice3 > "$DEST/coredevice-cmd.txt"
    note "iOS 27 helper: installed"
  else
    warn "Python 3.13 or newer is needed for stock iOS 27+ devices; install it and rerun with --stock"
  fi
  warn "Stock devices on iOS 26 and older also need the UI-automation helper app signed onto the"
  warn "device and running. See the README."
fi

# ------------------------------------------------------------------ launchers
if [ "$PLATFORM" = linux ]; then
  step "Adding iCast to the application menu"
  mkdir -p "$(dirname "$DESKTOP")"
  cat > "$DESKTOP" <<EOF
[Desktop Entry]
Type=Application
Name=iCast
Comment=Mirror and control an iPhone or iPad
Exec="$BIN/icast"
Icon=$DEST/icast.png
Terminal=false
Categories=Utility;
EOF
else
  step "Creating iCast.app in ~/Applications"
  mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
  cat > "$APP/Contents/MacOS/iCast" <<EOF
#!/bin/bash
exec "$BIN/icast" "\$@" >"\${TMPDIR:-/tmp}/icast.log" 2>&1
EOF
  chmod +x "$APP/Contents/MacOS/iCast"
  ICON_KEY=""
  if have sips && have iconutil && [ -f "$DEST/icast.png" ]; then
    SET="$TMP/icast.iconset"; mkdir -p "$SET"
    for s in 16 32 128 256; do
      sips -z $s $s "$DEST/icast.png" --out "$SET/icon_${s}x${s}.png" >/dev/null
      sips -z $((s * 2)) $((s * 2)) "$DEST/icast.png" --out "$SET/icon_${s}x${s}@2x.png" >/dev/null
    done
    iconutil -c icns "$SET" -o "$APP/Contents/Resources/icast.icns" && ICON_KEY="<key>CFBundleIconFile</key><string>icast</string>"
  fi
  cat > "$APP/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleName</key><string>iCast</string>
<key>CFBundleIdentifier</key><string>io.github.icast</string>
<key>CFBundleExecutable</key><string>iCast</string>
<key>CFBundlePackageType</key><string>APPL</string>
$ICON_KEY
</dict></plist>
EOF
fi

# Files downloaded with a browser carry macOS's quarantine flag, which blocks unsigned
# programs from starting; the user chose to install them, so clear it.
[ "$PLATFORM" = macos ] && xattr -dr com.apple.quarantine "$DEST" "$APP" 2>/dev/null || true

case ":$PATH:" in *":$BIN:"*) ;; *) warn "$BIN is not on your PATH; add it to use the icast command" ;; esac
step "iCast is installed in $DEST"
note "Plug in your iPhone or iPad, unlock it, tap Trust, then run: icast"
