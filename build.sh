#!/bin/bash
# Builds iCast.
#
#   bash build.sh             build for this computer (Windows: icast-cli.exe and iCast.exe;
#                             macOS and Linux: icast)
#   bash build.sh --release   build for every supported system and package the archives
#                             into dist/ (see scripts/package.py)
#
# The on-device server (device/icastd.m) is compiled first with an iOS toolchain on
# Linux; from Windows this runs inside WSL. See device/build.sh for its requirements.
# Set ICAST_WSL_DISTRO to pick a WSL distribution, or ICAST_SKIP_DEVICE=1 to reuse an
# already built device/build/icastd.
set -e
cd "$(dirname "$0")"

if [ "${ICAST_SKIP_DEVICE:-0}" != 1 ] || [ ! -f device/build/icastd ]; then
  case "$(uname -s)" in
    MINGW*|MSYS*|CYGWIN*)
      WSL=(wsl)
      [ -n "$ICAST_WSL_DISTRO" ] && WSL=(wsl -d "$ICAST_WSL_DISTRO")
      # cygpath -m gives C:/dir/... (forward slashes), which survives the trip through wsl.exe.
      here_in_wsl="$(MSYS_NO_PATHCONV=1 "${WSL[@]}" wslpath -a "$(cygpath -m "$PWD")" | tr -d '\r')"
      [ -n "$here_in_wsl" ] || { echo "could not translate $PWD to a WSL path" >&2; exit 1; }
      MSYS_NO_PATHCONV=1 "${WSL[@]}" -- bash -l "$here_in_wsl/device/build.sh" ;;
    *)
      bash device/build.sh ;;
  esac
fi

mkdir -p host/assets
cp device/build/icastd host/assets/icastd
cp assets/icast.png host/assets/icast.png
# Windows icon resource, generated from assets/icast.ico with a pinned tool version
# rather than committed as an opaque binary.
(cd host && go run github.com/akavel/rsrc@v0.10.2 -ico ../assets/icast.ico -arch amd64 -o rsrc_windows_amd64.syso)

# -trimpath keeps local directory names (and so the builder's user name) out of the binaries.
gobuild() { (cd host && CGO_ENABLED=0 GOOS="$1" GOARCH="$2" go build -trimpath -ldflags "-s -w $3" -o "$4" .); }

if [ "$1" = "--release" ]; then
  rm -rf build dist
  for target in windows/amd64/x64 linux/amd64/x64 linux/arm64/arm64 darwin/amd64/x64 darwin/arm64/arm64; do
    IFS=/ read -r goos goarch arch <<<"$target"
    platform=$goos; [ "$goos" = darwin ] && platform=macos
    out="$PWD/build/$platform-$arch"
    mkdir -p "$out"
    if [ "$goos" = windows ]; then
      gobuild "$goos" "$goarch" "" "$out/icast-cli.exe"
      gobuild "$goos" "$goarch" "-H windowsgui -X main.guiBuild=1" "$out/iCast.exe"
    else
      gobuild "$goos" "$goarch" "" "$out/icast"
    fi
    echo "built $platform-$arch"
  done
  python3 scripts/package.py 2>/dev/null || python scripts/package.py
  exit 0
fi

case "$(go env GOOS)" in
  windows)
    gobuild windows "$(go env GOARCH)" "" "$PWD/icast-cli.exe"
    gobuild windows "$(go env GOARCH)" "-H windowsgui -X main.guiBuild=1" "$PWD/iCast.exe" ;;
  *)
    gobuild "$(go env GOOS)" "$(go env GOARCH)" "" "$PWD/icast" ;;
esac
echo built
