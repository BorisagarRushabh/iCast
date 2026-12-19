<h1 align="center">iCast</h1>

<p align="center">Mirror and control an iPhone or iPad from your computer over USB.<br>
Windows, macOS and Linux.</p>

---

## Installation

The installer sets up everything iCast needs: iCast itself, the viewer that draws the
window, Apple's USB device support if it is missing, a launcher, and the terminal command.
Every download is checked against a SHA-256 checksum before it is installed.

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

iCast is then in the Start menu. To pin it, open Start, type **iCast**, right-click it and
choose **Pin to Start** or **Pin to taskbar**. In a new terminal the command is
`icast-cli`.

If Windows shows "Windows protected your PC" the first time, click **More info**, then
**Run anyway**.

### macOS

Open **Terminal** (Applications > Utilities) and run:

```sh
curl -fsSL https://raw.githubusercontent.com/BorisagarRushabh/iCast/main/install.sh | bash
```

Or download `iCast-macos-arm64.tar.gz` (Apple Silicon, M1 and later) or
`iCast-macos-x64.tar.gz` (Intel) from the
[latest release](https://github.com/BorisagarRushabh/iCast/releases/latest), then:

```sh
tar xzf iCast-macos-*.tar.gz
cd iCast-macos-*
./install.sh
```

iCast then appears in `~/Applications`, and `icast` works in the terminal. If `icast` is
not found, add `~/.local/bin` to your PATH:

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

The installer asks for your password (`sudo`) only to install the `usbmuxd` system package,
which Linux needs to talk to Apple devices. Make sure it is running:

```sh
sudo systemctl enable --now usbmuxd
```

iCast then appears in your application menu, and `icast` works in the terminal (add
`~/.local/bin` to your PATH if it is not found).

### First run

1. Plug the iPhone or iPad in with a USB cable, unlock it, and tap **Trust**.
2. Open **iCast**, or run `icast` in a terminal (`icast-cli` on Windows).

For a jailbroken device, an SSH server must be installed on it. For a device that is not
jailbroken, install with the stock option below.

### Installer options

| Windows | macOS / Linux | Effect |
|---|---|---|
| `-Stock` | `--stock` | Also install what devices that are not jailbroken need |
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

### Check a download yourself

Each release includes `SHA256SUMS.txt`. The installers check it automatically; to check by
hand, compare the matching line with:

```powershell
Get-FileHash iCast-windows-x64.zip -Algorithm SHA256     # Windows
```

```sh
shasum -a 256 iCast-*.tar.gz                             # macOS / Linux
```

### Update and uninstall

- **Update:** run the install command again.
- **Uninstall:** run the installer with `-Uninstall` (Windows) or `--uninstall`
  (macOS, Linux).
