<p align="center"><img src="assets/icast.png" width="128" alt="iCast icon"></p>

<h1 align="center">iCast</h1>

<p align="center">Mirror and control an iPhone or iPad from your computer over USB.<br>
Windows, macOS and Linux.</p>

---

iCast shows your iPhone or iPad screen live in a window on your computer and lets you use
it with the mouse and keyboard. It recognises whatever device is plugged in (model, iOS
version, jailbroken or not) and picks the best way to reach it.

> **Status.** Mirroring and control of **jailbroken** devices is verified on real hardware.
> Support for **stock** (not jailbroken) devices is implemented and tested against
> simulated devices only. See [Device support](#device-support).

## Features

- Live screen at up to 60 fps, hardware-encoded on the device
- Mouse as touch: click, drag, wheel scroll, two-finger pinch (Ctrl + drag)
- iOS edge gestures with the mouse: in from the left edge to go back, up from the bottom
  to go Home, along the bottom bar to switch apps
- Keyboard typing, with Ctrl+C / Ctrl+V / Ctrl+A mapped to Cmd
- Clipboard shared in both directions
- Home, app switcher, volume and side button from the keyboard
- Record the screen to a file
- On a jailbroken device nothing is installed: no tweak, no package, no respring

## Install

One command installs iCast and everything it needs.

**Windows** (PowerShell):

```powershell
irm https://raw.githubusercontent.com/BorisagarRushabh/iCast/main/install.ps1 | iex
```

**macOS and Linux**:

```sh
curl -fsSL https://raw.githubusercontent.com/BorisagarRushabh/iCast/main/install.sh | bash
```

Or download the archive for your system from
[Releases](https://github.com/BorisagarRushabh/iCast/releases), extract it and run the installer
inside (`install.ps1` on Windows, `./install.sh` elsewhere).

The installer sets up:

| | Windows | macOS | Linux |
|---|---|---|---|
| iCast | `%LOCALAPPDATA%\iCast` | `~/Library/Application Support/iCast` | `~/.local/share/icast` |
| Viewer runtime (downloaded, checksum-verified) | yes | yes | yes |
| Apple USB device support | Apple Devices app, if missing | built in | `usbmuxd` package (asks for sudo) |
| Launcher | Start menu shortcut | `~/Applications/iCast.app` | application menu entry |
| Command | `icast-cli` on PATH | `icast` in `~/.local/bin` | `icast` in `~/.local/bin` |

Add `-Stock` (Windows) or `--stock` (macOS, Linux) to also install what non-jailbroken
devices need. Run the installer again with `-Uninstall` / `--uninstall` to remove iCast.

## Use

Plug the device in, unlock it and tap **Trust**. Then start **iCast** from the Start menu,
Applications folder or application menu, or from a terminal:

```
icast                         open the mirror window          (icast-cli on Windows)
icast devices                 list connected devices and how iCast will reach each one
icast --max-size 1200         limit the video size
icast --record screen.mp4     record while mirroring
icast --help                  all options
```

### Controls

| In the window | On the device |
|---|---|
| Left click / drag | Tap / swipe |
| Ctrl + drag | Two-finger pinch |
| Mouse wheel | Scroll |
| Drag in from the left edge | Back |
| Drag up from the bottom edge | Home (pause mid-way for the app switcher) |
| Drag along the bottom edge | Switch apps |
| Right click, `MOD+b` | Back |
| Middle click, `MOD+h` | Home |
| `MOD+s` | App switcher |
| `MOD+p` | Side button |
| `MOD+↑` / `MOD+↓` | Volume |
| `MOD+n` / `MOD+n+n` | Notification Centre / Control Centre |
| `MOD+←` / `MOD+→` | Rotate the window |
| `MOD+f` | Full screen |
| Typing | Keyboard input (US layout) |
| `Ctrl+C` / `Ctrl+V` / `Ctrl+A` | Cmd+C / Cmd+V / Cmd+A |

`MOD` is left Alt or left Super (Windows / Command key).

## Device support

| Device | Mode | What the device needs | Status |
|---|---|---|---|
| Jailbroken, iOS 14+ | `jailbreak` | An SSH server | Verified on an A11 iPhone, iOS 16 |
| Stock, iOS / iPadOS 27+ | `coredevice` | Developer Mode on | Tested against a simulator only |
| Stock, iOS / iPadOS 26 and older | `wda` | A UI-automation helper app, signed with your Apple ID and running | Tested against a simulator only |

The mode is chosen automatically: if the device answers on an SSH port it is treated as
jailbroken, otherwise the iOS version decides. Set `ICAST_BACKEND` to `jailbreak`,
`coredevice` or `wda` to force one.

- **`jailbreak`** is the fast path: full frame rate, live multi-touch, clipboard.
- **`coredevice`** uses the developer screen and input services built into iOS 27 and later.
  Real touches, hardware buttons, keyboard and clipboard; one finger only. Turning on
  Developer Mode restarts the device once. Needs the installer's stock option.
- **`wda`** is the slow path, because iOS 26 and older offer no way to inject input without
  a signed helper app on the device. Video has more delay, a click or drag is sent when the
  mouse button is released, and there is no clipboard. A free Apple ID signature expires
  after 7 days.

Not yet tested: iPads, rootless jailbreaks, iOS 14 and 15, and the macOS and Linux builds
on real hardware.

## Settings

| Variable | Meaning |
|---|---|
| `ICAST_BACKEND` | `jailbreak`, `coredevice` or `wda`; automatic by default |
| `ICAST_SERIAL` | Device UDID for `probe` and `input` when several are connected |
| `ICAST_SSH_USER`, `ICAST_SSH_PASSWORD`, `ICAST_SSH_KEY`, `ICAST_SSH_PORT` | SSH login for jailbroken devices. Defaults: `root`; your `~/.ssh` key, then the stock password `alpine`; ports 22, 44 and 2222 |
| `ICAST_RUNTIME` | Folder of the viewer runtime, if not the installed one |

## Security notes

**What iCast protects against**

- **Network exposure.** Everything travels over the USB cable. iCast's local services
  listen on loopback only, and the on-device server listens on the device's loopback only.
- **Other apps on the device.** Every connection to the on-device server must present a
  random 128-bit session token within 3 seconds, compared in constant time, with at most
  four unauthenticated connections at once. The token reaches the server on its standard
  input, so it never appears in the device's process list.
- **A fake device service on the PC.** The device's SSH host key is pinned on first
  contact (per device, in `known_hosts` inside the install folder). If it ever differs,
  iCast stops before sending any password.
- **Tampering on the device.** The server is uploaded into a fresh folder that only root
  can enter (created with `mktemp`, mode 0700). It deletes itself when it starts, and the
  folder is removed when the session ends.
- **Planted files on the PC.** iCast reads its runtime and settings only from its install
  folder, never from files next to a copy of the executable. Session files live in a
  private (0700) folder inside it, not in a shared temp folder.
- **Untrusted text from the device.** Device names and other strings are stripped of
  control characters before they are shown.
- **Downloads.** Installers pin the versions they fetch and check SHA-256 sums: the viewer
  runtime against sums built into the installer, iCast's archives against the release's
  `SHA256SUMS.txt`. The iOS 27 helper package is pinned to a tested version and installed
  in a private virtual environment.
- **Build.** Release binaries are built with a patched Go toolchain (pinned in `go.mod`),
  with local paths stripped (`-trimpath`). No prebuilt binaries are committed.

**What it does not protect against**

- **A first connection to an impersonated device.** Key pinning is trust-on-first-use.
- **Other programs running as you.** Like any desktop app, iCast cannot defend against
  malware already running under your account.
- **The default password.** If no password or key is set, iCast tries the well-known
  jailbreak default `alpine`. Change the root password on a jailbroken device and set
  `ICAST_SSH_PASSWORD`, or use an SSH key.
- **Clipboard sync.** Anything copied on the device, passwords included, reaches the PC
  clipboard while mirroring. Start with `--no-clipboard-autosync` to turn it off.
- **The on-device server's privileges.** It is signed with private entitlements for
  screen capture and input. Read `device/ent.plist` and `device/icastd.m` before you run it.

Use iCast only on devices you own or are authorised to test.

## Build from source

Requirements: Go (the right toolchain version is fetched automatically), Python 3, and for the on-device server an iOS arm64 toolchain on
Linux (from Windows it runs inside WSL; see `device/build.sh`).

```
bash build.sh             # build for this computer
bash build.sh --release   # build every platform and package dist/ archives
```

Unit tests: `go test ./...` in `host/` (after one build, which produces the embedded
device server).

### Layout

| Path | What |
|---|---|
| `device/icastd.m`, `device/ent.plist` | On-device server for jailbroken devices, and its entitlements |
| `host/usbmux.go`, `host/lockdown.go` | Device discovery, USB port forwarding and identification |
| `host/adb.go`, `host/bridge.go` | Viewer launcher, viewer protocol, mode selection |
| `host/control.go` | Mouse and keyboard to touch and HID translation |
| `host/device.go` | `jailbreak` mode |
| `host/backend_coredevice.go`, `host/hevc.go` | `coredevice` mode |
| `host/backend_wda.go` | `wda` mode |
| `host/mock*.go` | Simulated devices for testing without hardware |
| `install.ps1`, `install.sh` | Installers |

### Testing without a device

```
ICAST_MOCK=1 icast                                       # simulated jailbroken device

icast mock-coredevice 18555 &
ICAST_BACKEND=coredevice ICAST_COREDEVICE_URL=http://127.0.0.1:18555 icast

icast mock-wda 18600 &
ICAST_BACKEND=wda ICAST_WDA_URL=http://127.0.0.1:18600 ICAST_WDA_MJPEG_URL=http://127.0.0.1:18601 icast
```

The simulators need ffmpeg with libx264 and libx265.

## Known limits

- Landscape apps appear sideways; rotate the window with `MOD+←` / `MOD+→`. Touches stay
  correct.
- No audio.
- Typing is US-layout ASCII; paste other text with `Ctrl+V`.
- With `--no-window`, control is off (nothing to click).
- Protected (DRM) video is expected to capture as black; not checked.

---

iPhone, iPad and iOS are trademarks of Apple Inc. iCast is not affiliated with Apple.
