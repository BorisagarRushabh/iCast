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

## Quick start

1. Install iCast with the one-line command for your system (below).
2. Plug your iPhone or iPad into the computer with a USB cable, unlock it, and tap
   **Trust** when it asks.
3. Open **iCast** (Start menu, Applications folder, or application menu), or run `icast`
   in a terminal (`icast-cli` on Windows).

A window opens showing the device's screen. Click, drag and type to use it.

## Download and install

The installers set up everything iCast needs: iCast itself, the viewer runtime that draws
the window (downloaded from its official release and checked against a pinned SHA-256),
Apple's USB device support if it is missing, a launcher, and the terminal command.
Nothing else needs to be installed by hand.

### Windows 10 and 11

**Option A: one command.** Open **PowerShell** (press Start, type `PowerShell`, press
Enter) and run:

```powershell
irm https://raw.githubusercontent.com/BorisagarRushabh/iCast/main/install.ps1 | iex
```

**Option B: download the zip.**

1. Download `iCast-windows-x64.zip` from the
   [latest release](https://github.com/BorisagarRushabh/iCast/releases/latest).
2. Right-click the zip, choose **Extract All**, and open the extracted folder.
3. In that folder, click the address bar, type `powershell` and press Enter.
4. Run:

   ```powershell
   powershell -ExecutionPolicy Bypass -File install.ps1
   ```

When it finishes, iCast is in the Start menu. To pin it, open Start, type **iCast**,
right-click it and choose **Pin to Start** or **Pin to taskbar**. In a new terminal, the
command is `icast-cli`.

If Windows shows "Windows protected your PC" the first time, click **More info**, then
**Run anyway**. iCast is not code-signed.

### macOS

Open **Terminal** (Applications > Utilities) and run:

```sh
curl -fsSL https://raw.githubusercontent.com/BorisagarRushabh/iCast/main/install.sh | bash
```

Or download `iCast-macos-arm64.tar.gz` (Apple Silicon: M1 and later) or
`iCast-macos-x64.tar.gz` (Intel) from the
[latest release](https://github.com/BorisagarRushabh/iCast/releases/latest), then:

```sh
tar xzf iCast-macos-*.tar.gz
cd iCast-macos-*
./install.sh
```

iCast then appears as **iCast** in `~/Applications`, and `icast` works in the terminal.
If `icast` is not found, add `~/.local/bin` to your PATH:

```sh
echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc && source ~/.zshrc
```

### Linux

Open a terminal and run:

```sh
curl -fsSL https://raw.githubusercontent.com/BorisagarRushabh/iCast/main/install.sh | bash
```

Or download `iCast-linux-x64.tar.gz` (most PCs) or `iCast-linux-arm64.tar.gz` (ARM, such
as a Raspberry Pi) from the
[latest release](https://github.com/BorisagarRushabh/iCast/releases/latest), then:

```sh
tar xzf iCast-linux-*.tar.gz
cd iCast-linux-*
./install.sh
```

The installer asks for your password (`sudo`) only to install the `usbmuxd` system
package, which Linux needs to talk to Apple devices. It supports apt, dnf, pacman and
zypper. Make sure the service is running:

```sh
sudo systemctl enable --now usbmuxd
```

iCast then appears in your application menu, and `icast` works in the terminal (add
`~/.local/bin` to your PATH if it is not found).

### Installer options

| Windows | macOS / Linux | Effect |
|---|---|---|
| `-Stock` | `--stock` | Also install what non-jailbroken devices need (see [Set up your device](#set-up-your-device)) |
| `-Dest <folder>` | `--dest <folder>` | Install somewhere other than the default |
| `-NoShortcut` | | Skip the Start menu shortcut |
| `-NoPath` | `--bin <folder>` | Skip adding the command to PATH / choose where the `icast` command goes |
| | `--no-system-packages` | Never call the package manager |
| `-Uninstall` | `--uninstall` | Remove iCast |

To pass options to the one-line installer:

```powershell
# Windows
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/BorisagarRushabh/iCast/main/install.ps1))) -Stock
```

```sh
# macOS / Linux
curl -fsSL https://raw.githubusercontent.com/BorisagarRushabh/iCast/main/install.sh | bash -s -- --stock
```

Where things go:

| | Windows | macOS | Linux |
|---|---|---|---|
| iCast | `%LOCALAPPDATA%\iCast` | `~/Library/Application Support/iCast` | `~/.local/share/icast` |
| Apple USB support | Apple Devices app (Microsoft Store), if missing | built in | `usbmuxd` package |
| Launcher | Start menu shortcut | `~/Applications/iCast.app` | application menu entry |
| Command | `icast-cli` | `icast` (in `~/.local/bin`) | `icast` (in `~/.local/bin`) |

### Check a download yourself

Each release has a `SHA256SUMS.txt` file. The installers check it automatically; to check
by hand:

```powershell
# Windows
Get-FileHash iCast-windows-x64.zip -Algorithm SHA256
```

```sh
# macOS / Linux
shasum -a 256 iCast-*.tar.gz
```

and compare with the matching line in `SHA256SUMS.txt`.

### Update and uninstall

- **Update:** run the install command again. It replaces iCast and keeps your settings.
- **Uninstall:** run the installer with `-Uninstall` (Windows) or `--uninstall`
  (macOS, Linux). Apple's device support, Python and ffmpeg are left in place.

## Set up your device

iCast picks one of three modes for each device automatically (details under
[Device support](#device-support)).

### Jailbroken iPhone or iPad (iOS 14 and later)

1. Install an SSH server from your jailbreak's package manager (OpenSSH, or Dropbear if
   your jailbreak ships it). Many jailbreaks include one already.
2. **Change the root password.** On the device, open a terminal app and run `passwd`.
   Leaving the default password `alpine` lets anyone on the same network log in as root.
3. Tell iCast the password, or use an SSH key (better):

   ```powershell
   # Windows: remembered for new terminals
   setx ICAST_SSH_PASSWORD "your-password"
   ```

   ```sh
   # macOS / Linux: add to ~/.zshrc or ~/.bashrc
   export ICAST_SSH_PASSWORD='your-password'
   ```

   To use a key instead, create one with `ssh-keygen -t ed25519` if you have none, then
   copy your public key to the device once (this uses the password one last time):

   ```sh
   # icast-cli on Windows
   icast probe sh "mkdir -p ~/.ssh && chmod 700 ~/.ssh && echo '$(cat ~/.ssh/id_ed25519.pub)' >> ~/.ssh/authorized_keys"
   ```

   iCast tries `~/.ssh/id_ed25519`, `id_rsa` and `id_ecdsa` automatically.

Nothing is installed on the device. iCast copies a small server to a private temporary
folder for each session and removes it afterwards.

### Stock iPhone or iPad on iOS / iPadOS 27 and later

1. Install with the stock option (`-Stock` on Windows, `--stock` on macOS and Linux).
   This adds Python 3.13 and the helper iCast uses for these devices.
2. Turn on **Developer Mode** on the device: **Settings > Privacy & Security > Developer
   Mode**, switch it on, and let the device restart. Confirm when it asks after the
   restart.
3. Close any app that is using the camera or microphone; the device will not share its
   screen while one is.

### Stock iPhone or iPad on iOS 26 and earlier

These versions only allow input through a signed UI-automation helper app running on the
device. Build and sign that helper with your Apple ID (a free account works, but its
signature expires after 7 days), install it on the device, start it, and install iCast
with the stock option for ffmpeg. This is the slowest mode; see
[Device support](#device-support).

## Use

Start **iCast** from the Start menu, Applications folder or application menu. From a
terminal (`icast-cli` on Windows, `icast` elsewhere):

```
icast                          open the mirror window
icast devices                  list connected devices and how iCast will reach each one
icast -s <udid>                pick a device when several are connected
icast --max-size 1200          limit the video size (faster on slow computers)
icast --max-fps 30             limit the frame rate
icast --record screen.mp4      record while mirroring (.mp4 or .mkv)
icast --no-window --record screen.mkv --time-limit 30   record 30 s without a window
icast --always-on-top          keep the window above others
icast -f                       start full screen
icast -n                       view only, no control
icast --no-clipboard-autosync  do not share the clipboard
icast --help                   all options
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
| `MOD+q` | Quit |
| Typing | Keyboard input (US layout) |
| `Ctrl+C` / `Ctrl+V` / `Ctrl+A` | Cmd+C / Cmd+V / Cmd+A |

`MOD` is left Alt or left Super (the Windows key, or Command on a Mac).

## Troubleshooting

| Problem | What to do |
|---|---|
| "no iPhone connected over USB" | Unlock the device, tap **Trust**, try another cable or port. On Linux check `systemctl status usbmuxd`. |
| "cannot reach the Apple device service" | Windows: rerun the installer (it installs Apple Devices). Linux: `sudo systemctl enable --now usbmuxd`. |
| "could not open SSH to the phone" | Jailbroken devices: make sure an SSH server is installed and set `ICAST_SSH_PASSWORD` (see [Set up your device](#set-up-your-device)). |
| "the SSH host key of device ... has changed" | Expected after reinstalling the jailbreak or SSH server: delete that device's line from `known_hosts` in the install folder. Otherwise, do not connect: something is impersonating the device. |
| "the iCast viewer runtime is not installed" | Run the installer again. |
| "stock devices on iOS 27+ need the iOS 27 helper" | Run the installer again with `-Stock` / `--stock`. |
| The window opens and closes at once | Run `icast-cli` (Windows) or `icast` in a terminal to see the message. iCast.exe also writes `%TEMP%\icast.log`; the macOS app writes `$TMPDIR/icast.log`. |
| The picture is black | Wake and unlock the device. Protected video (streaming apps) is not captured. |
| Typed characters come out wrong | Typing assumes a US keyboard layout; paste other text with `Ctrl+V`. |
| An app appears sideways | Rotate the window with `MOD+←` / `MOD+→`. |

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
