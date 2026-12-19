#!/bin/bash
# Builds icastd (arm64, iOS 14+) on Linux or WSL with an iOS arm64 clang toolchain and an
# iPhoneOS SDK, laid out as $THEOS/toolchain/linux/iphone/bin and $THEOS/sdks. The binary
# is then fake-signed with the entitlements in ent.plist.
#
# THEOS (default ~/theos) and ICAST_SDK (default iPhoneOS16.5.sdk) select the toolchain.
set -euo pipefail
cd "$(dirname "$0")"
THEOS="${THEOS:-$HOME/theos}"
BIN="$THEOS/toolchain/linux/iphone/bin"
SDK="$THEOS/sdks/${ICAST_SDK:-iPhoneOS16.5.sdk}"
mkdir -p build
"$BIN/clang" -target arm64-apple-ios14.0 -isysroot "$SDK" -fobjc-arc -O2 -Wall -Wno-deprecated-declarations \
  -fuse-ld="$BIN/ld" -Wl,-platform_version,ios,14.0,16.5 \
  -framework Foundation -framework CoreFoundation -framework CoreGraphics -framework CoreMedia \
  -framework CoreVideo -framework VideoToolbox -framework ImageIO -framework IOSurface -framework IOKit \
  -o build/icastd icastd.m
"$THEOS/bin/ldid" -Sent.plist build/icastd
ls -l build/icastd
