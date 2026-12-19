<#
.SYNOPSIS
    Installs iCast and everything it needs on Windows 10 or 11.

.DESCRIPTION
    One script, nothing to set up by hand:
      - iCast itself (iCast.exe and icast-cli.exe)
      - the viewer runtime that draws the mirror window (downloaded and checksum-verified)
      - Apple's USB device driver, if it is missing (Apple Devices, from the Microsoft Store)
      - with -Stock: the extra components for devices that are not jailbroken
      - a Start menu shortcut, and icast-cli on your PATH

    Run it from an extracted release folder, or straight from the web:
      powershell -ExecutionPolicy Bypass -File install.ps1
      irm https://raw.githubusercontent.com/BorisagarRushabh/iCast/main/install.ps1 | iex

.PARAMETER Stock
    Also install what non-jailbroken devices need: Python 3.13 with the iOS 27 helper
    package, and ffmpeg.

.PARAMETER Dest
    Install folder. Default: %LOCALAPPDATA%\iCast

.PARAMETER NoShortcut
    Do not create the Start menu shortcut.

.PARAMETER NoPath
    Do not add the install folder to your PATH.

.PARAMETER Uninstall
    Remove iCast, its runtime, the shortcut and the PATH entry.
#>
[CmdletBinding()]
param(
    [switch]$Stock,
    [string]$Dest = (Join-Path $env:LOCALAPPDATA 'iCast'),
    [switch]$NoShortcut,
    [switch]$NoPath,
    [switch]$Uninstall,
    # GitHub repository and release that publish the iCast archives.
    [string]$Repo = 'BorisagarRushabh/iCast',
    [string]$Version = '1.0.0'
)

$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'   # Invoke-WebRequest is far slower with the progress bar
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12

# Viewer runtime: a pinned upstream build, verified by SHA-256 before it is used.
$RuntimeUrl    = 'https://github.com/Genymobile/scrcpy/releases/download/v4.1/scrcpy-win64-v4.1.zip'
$RuntimeSha256 = '5b12172b3264b2889f4583ee64752ce832e29bc8b1089dca81093459697165db'

$Shortcut = Join-Path ([Environment]::GetFolderPath('Programs')) 'iCast.lnk'

function Step($msg) { Write-Host "==> $msg" -ForegroundColor Cyan }
function Note($msg) { Write-Host "    $msg" }
function Warn($msg) { Write-Host "    $msg" -ForegroundColor Yellow }

function Remove-FromUserPath($dir) {
    $p = [Environment]::GetEnvironmentVariable('Path', 'User')
    if (-not $p) { return }
    $kept = $p.Split(';') | Where-Object { $_ -and ($_.TrimEnd('\') -ne $dir.TrimEnd('\')) }
    [Environment]::SetEnvironmentVariable('Path', ($kept -join ';'), 'User')
}

function Test-Command($name) { [bool](Get-Command $name -ErrorAction SilentlyContinue) }

function Invoke-Winget([string[]]$wingetArgs) {
    if (-not (Test-Command 'winget')) { return $false }
    & winget @wingetArgs --accept-package-agreements --accept-source-agreements --silent | Out-Host
    return ($LASTEXITCODE -eq 0)
}

# --------------------------------------------------------------------------------------
if ($Uninstall) {
    Step "Removing iCast from $Dest"
    Get-Process iCast, icast-cli, icast-viewer -ErrorAction SilentlyContinue | Stop-Process -Force
    if (Test-Path $Dest) { Remove-Item $Dest -Recurse -Force }
    if (Test-Path $Shortcut) { Remove-Item $Shortcut -Force }
    Remove-FromUserPath $Dest
    [Environment]::SetEnvironmentVariable('ICAST_HOME', $null, 'User')
    Step 'Done. (Apple Devices, Python and ffmpeg were left installed.)'
    return
}

New-Item -ItemType Directory -Force -Path $Dest | Out-Null
$tmp = Join-Path ([IO.Path]::GetTempPath()) ("icast-install-" + [guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force -Path $tmp | Out-Null

try {
    # ---------------------------------------------------------------- iCast itself
    Step 'Installing iCast'
    $here = $PSScriptRoot
    if ($here -and (Test-Path (Join-Path $here 'iCast.exe')) -and (Test-Path (Join-Path $here 'icast-cli.exe'))) {
        $src = $here
        Note "from $src"
    } else {
        if ($Repo -like 'OWNER/*') { throw 'this installer has no release location set; run it from an extracted release folder, or pass -Repo owner/name' }
        $asset = 'iCast-windows-x64.zip'
        $base = "https://github.com/$Repo/releases/download/v$Version"
        $zip = Join-Path $tmp $asset
        Note "downloading $base/$asset"
        Invoke-WebRequest -Uri "$base/$asset" -OutFile $zip -UseBasicParsing
        # Saved to a file and read as text: GitHub serves it as binary data.
        $sumsFile = Join-Path $tmp 'SHA256SUMS.txt'
        Invoke-WebRequest -Uri "$base/SHA256SUMS.txt" -OutFile $sumsFile -UseBasicParsing
        $sums = Get-Content -Path $sumsFile -Raw
        $want = ($sums -split "`n" | Where-Object { $_ -match "\s$([regex]::Escape($asset))\s*$" } | ForEach-Object { ($_ -split '\s+')[0] }) | Select-Object -First 1
        $got = (Get-FileHash $zip -Algorithm SHA256).Hash.ToLower()
        if (-not $want -or $got -ne $want.ToLower()) { throw "checksum mismatch for $asset; not installing it" }
        Note 'checksum verified'
        $src = Join-Path $tmp 'icast'
        Expand-Archive -Path $zip -DestinationPath $src -Force
        $inner = Get-ChildItem $src -Recurse -Filter 'iCast.exe' | Select-Object -First 1
        if (-not $inner) { throw 'the release zip does not contain iCast.exe' }
        $src = $inner.DirectoryName
    }
    Get-Process iCast, icast-cli -ErrorAction SilentlyContinue | Stop-Process -Force
    foreach ($f in 'iCast.exe', 'icast-cli.exe', 'icast.png', 'README.md', 'LICENSE') {
        $p = Join-Path $src $f
        if (Test-Path $p) { Copy-Item $p -Destination $Dest -Force }
    }

    # ---------------------------------------------------------------- viewer runtime
    Step 'Installing the viewer runtime'
    $runtime = Join-Path $Dest 'runtime'
    $viewer = Join-Path $runtime 'icast-viewer.exe'
    $marker = Join-Path $runtime '.sha256'
    if ((Test-Path $viewer) -and (Test-Path $marker) -and ((Get-Content $marker -Raw).Trim() -eq $RuntimeSha256)) {
        Note 'already installed'
    } else {
        $zip = Join-Path $tmp 'runtime.zip'
        Invoke-WebRequest -Uri $RuntimeUrl -OutFile $zip -UseBasicParsing
        $hash = (Get-FileHash $zip -Algorithm SHA256).Hash.ToLower()
        if ($hash -ne $RuntimeSha256) { throw "viewer runtime checksum mismatch (got $hash); not installing it" }
        Note 'checksum verified'
        $x = Join-Path $tmp 'runtime'
        Expand-Archive -Path $zip -DestinationPath $x -Force
        $root = (Get-ChildItem $x -Recurse -Filter '*.exe' | Where-Object { $_.Name -notlike 'adb*' } | Select-Object -First 1).DirectoryName
        Get-Process icast-viewer -ErrorAction SilentlyContinue | Stop-Process -Force
        if (Test-Path $runtime) { Remove-Item $runtime -Recurse -Force }
        New-Item -ItemType Directory -Force -Path $runtime | Out-Null
        Copy-Item (Join-Path $root '*') -Destination $runtime -Recurse -Force
        # iCast talks to the device itself, so the runtime's own device tools and launchers
        # are not needed.
        Get-ChildItem $runtime | Where-Object { $_.Name -like 'adb*' -or $_.Name -like 'Adb*' -or $_.Extension -in '.bat', '.vbs' } |
            Remove-Item -Force
        $exe = Get-ChildItem $runtime -Filter '*.exe' | Select-Object -First 1
        Rename-Item $exe.FullName 'icast-viewer.exe'
        # Window icon: the runtime reads <name>.png next to its executable.
        $iconSrc = Join-Path $Dest 'icast.png'
        if (Test-Path $iconSrc) {
            Get-ChildItem $runtime -Filter '*.png' | ForEach-Object { Copy-Item $iconSrc $_.FullName -Force }
        }
        Set-Content -Path $marker -Value $RuntimeSha256 -NoNewline
    }

    # ---------------------------------------------------------------- Apple USB driver
    Step 'Checking the Apple device driver'
    $amds = Get-Service -Name 'Apple Mobile Device Service' -ErrorAction SilentlyContinue
    $listening = Get-NetTCPConnection -LocalPort 27015 -State Listen -ErrorAction SilentlyContinue
    if ($amds -or $listening) {
        Note 'present'
    } else {
        Note 'not found; installing Apple Devices from the Microsoft Store'
        if (-not (Invoke-Winget @('install', '--id', '9NP83LWLPZ9K', '--source', 'msstore'))) {
            Warn 'Could not install it automatically. Install "Apple Devices" from the Microsoft Store'
            Warn '(or iTunes), then plug the device in and tap Trust.'
        }
    }

    # ---------------------------------------------------------------- stock-device extras
    if ($Stock) {
        Step 'Installing components for devices that are not jailbroken'
        if (Test-Command 'ffmpeg') {
            Note 'ffmpeg: present'
        } elseif (Invoke-Winget @('install', '--id', 'Gyan.FFmpeg', '--source', 'winget')) {
            Note 'ffmpeg: installed'
        } else {
            Warn 'ffmpeg: could not install it; install ffmpeg and make sure it is on PATH'
        }

        $python = $null
        if (Test-Command 'py') {
            try { $python = (& py -3.13 -c 'import sys; print(sys.executable)' 2>$null) } catch { }
        }
        if (-not $python) {
            Note 'Python 3.13: installing'
            Invoke-Winget @('install', '--id', 'Python.Python.3.13', '--source', 'winget') | Out-Null
            $cand = Join-Path $env:LOCALAPPDATA 'Programs\Python\Python313\python.exe'
            if (Test-Path $cand) { $python = $cand }
        }
        if ($python) {
            $python = $python.Trim()
            Note "Python: $python"
            # A private virtual environment, with the helper pinned to a tested version.
            $venv = Join-Path $Dest 'venv'
            & $python -m venv $venv
            $vpy = Join-Path $venv 'Scripts\python.exe'
            & $vpy -m pip install --quiet --disable-pip-version-check 'pymobiledevice3==11.78.1' | Out-Host
            if ($LASTEXITCODE -ne 0) { throw 'installing the iOS 27 helper package failed' }
            # One argument per line: the command iCast runs for iOS 27+ devices.
            Set-Content -Path (Join-Path $Dest 'coredevice-cmd.txt') -Value @($vpy, '-m', 'pymobiledevice3')
            Note 'iOS 27 helper: installed'
        } else {
            Warn 'Could not install Python 3.13; stock iOS 27+ devices will not work until it is installed.'
        }
        Warn 'Stock devices on iOS 26 and older also need the UI-automation helper app signed onto the'
        Warn 'device and running. See the README.'
    }

    # ---------------------------------------------------------------- shortcut and PATH
    if (-not $NoShortcut) {
        Step 'Creating the Start menu shortcut'
        $s = (New-Object -ComObject WScript.Shell).CreateShortcut($Shortcut)
        $s.TargetPath = Join-Path $Dest 'iCast.exe'
        $s.WorkingDirectory = $Dest
        $s.IconLocation = (Join-Path $Dest 'iCast.exe') + ',0'
        $s.Description = 'Mirror and control an iPhone or iPad'
        $s.Save()
        Note 'Open Start, type iCast, right-click it and choose Pin to Start or Pin to taskbar.'
    }
    # iCast reads its runtime and settings only from its install folder; tell it where
    # that is when it is not the default.
    if ($Dest.TrimEnd('\') -ne (Join-Path $env:LOCALAPPDATA 'iCast')) {
        [Environment]::SetEnvironmentVariable('ICAST_HOME', $Dest, 'User')
        $env:ICAST_HOME = $Dest
    } else {
        [Environment]::SetEnvironmentVariable('ICAST_HOME', $null, 'User')
    }
    if (-not $NoPath) {
        $p = [Environment]::GetEnvironmentVariable('Path', 'User')
        if (-not (($p -split ';') -contains $Dest)) {
            Step 'Adding iCast to your PATH'
            [Environment]::SetEnvironmentVariable('Path', ((@($p, $Dest) | Where-Object { $_ }) -join ';'), 'User')
            Note 'Open a new terminal to use icast-cli.'
        }
    }

    Step "iCast is installed in $Dest"
    Note 'Plug in your iPhone or iPad, unlock it, tap Trust, then start iCast.'
}
finally {
    Remove-Item $tmp -Recurse -Force -ErrorAction SilentlyContinue
}
