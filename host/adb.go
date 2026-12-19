package main

// The viewer runtime reaches its device through an `adb` executable. Launched with
// ADB=<this exe> it calls iCast instead; this file answers the commands it issues, and
// starts the viewer.

import (
	"bytes"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

//go:embed assets/icast.png
var iconPNG []byte

// guiBuild is set to "1" at link time for the windowless iCast.exe.
var guiBuild string

func portFile(id string) string {
	// The id comes from the viewer's command line; keep it to a safe file name.
	id = strings.Map(func(r rune) rune {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return -1
	}, id)
	return filepath.Join(runDir(), "tunnel-"+id+".port")
}

// tunnelID extracts the session id from a tunnel name such as "localabstract:<prefix>_<id>".
func tunnelID(name string) string {
	if i := strings.LastIndex(name, "_"); i >= 0 {
		return name[i+1:]
	}
	return strings.TrimPrefix(name, "localabstract:")
}

func adbMain(args []string) int {
	serial := ""
	for len(args) >= 2 && args[0] == "-s" {
		serial = args[1]
		args = args[2:]
	}
	if len(args) == 0 {
		return 1
	}
	switch args[0] {
	case "start-server", "kill-server":
		return 0
	case "devices":
		fmt.Println("List of devices attached")
		if env("MOCK") != "" {
			fmt.Println("mock-iphone\tdevice product:iPhone model:iPhone_mock device:iPhone transport_id:1")
			return 0
		}
		devs, err := muxListDevices()
		if err != nil {
			fmt.Fprintln(os.Stderr, "icast:", err)
			return 1
		}
		for i, d := range devs {
			if d.Conn == "USB" {
				fmt.Printf("%s\tdevice product:iPhone model:iPhone device:iPhone transport_id:%d\n", d.Serial, i+1)
			}
		}
		return 0
	case "push":
		return 0 // the real server is embedded in this executable and pushed over SSH
	case "reverse":
		if len(args) >= 2 && args[1] == "--remove" {
			if len(args) >= 3 {
				os.Remove(portFile(tunnelID(args[2])))
			}
			return 0
		}
		if len(args) >= 3 {
			port := strings.TrimPrefix(args[2], "tcp:")
			if err := os.WriteFile(portFile(tunnelID(args[1])), []byte(port), 0o600); err != nil {
				fmt.Fprintln(os.Stderr, "icast:", err)
				return 1
			}
			return 0
		}
		return 1
	case "forward":
		// Only the reverse tunnel (the viewer listens, iCast connects) is implemented; the
		// viewer only asks for a forward tunnel if the reverse one failed.
		return 1
	case "shell":
		line := strings.Join(args[1:], " ")
		if !strings.Contains(line, "app_process") {
			return 0 // property queries and the like: nothing to report
		}
		params := map[string]string{}
		for _, tok := range strings.Fields(line) {
			if k, v, ok := strings.Cut(tok, "="); ok {
				params[k] = v
			}
		}
		raw, err := os.ReadFile(portFile(params["scid"]))
		if err != nil {
			fmt.Fprintln(os.Stderr, "icast: no tunnel registered for session", params["scid"])
			return 1
		}
		port, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
		if err := runBridge(serial, params, port); err != nil {
			fmt.Fprintln(os.Stderr, "icast: ERROR:", err)
			return 1
		}
		return 0
	case "install":
		fmt.Fprintln(os.Stderr, "icast: installing apps by drag and drop is not supported on iOS")
		return 1
	}
	return 0
}

// viewerName is the viewer runtime's executable, as install.ps1 / install.sh name it.
func viewerName() string {
	if runtime.GOOS == "windows" {
		return "icast-viewer.exe"
	}
	return "icast-viewer"
}

// dataDir is where the installers put iCast and its runtime.
func dataDir() string {
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "iCast")
		}
	case "darwin":
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, "Library", "Application Support", "iCast")
		}
	default:
		if d := os.Getenv("XDG_DATA_HOME"); d != "" {
			return filepath.Join(d, "icast")
		}
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, ".local", "share", "icast")
		}
	}
	return ""
}

// icastHome is the folder the installer put iCast in: ICAST_HOME if set (the installers
// set it for a custom location), otherwise the default per-system location. Runtime and
// settings are only ever read from here, never from beside whatever executable runs, so
// files dropped next to a downloaded copy cannot be picked up.
func icastHome() string {
	if d := env("HOME"); d != "" {
		return d
	}
	return dataDir()
}

// runDir is a private (0700) folder for the small files that pass session state
// between the viewer's helper invocations.
func runDir() string {
	base := icastHome()
	if base == "" {
		base, _ = os.UserCacheDir()
	}
	d := filepath.Join(base, "run")
	os.MkdirAll(d, 0o700)
	return d
}

// findViewer locates the viewer runtime that the installer sets up.
func findViewer() (string, error) {
	var dirs []string
	if d := env("RUNTIME"); d != "" {
		dirs = append(dirs, d)
	}
	if h := icastHome(); h != "" {
		dirs = append(dirs, filepath.Join(h, "runtime"))
	}
	for _, d := range dirs {
		p := filepath.Join(d, viewerName())
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	installer := "install.sh"
	if runtime.GOOS == "windows" {
		installer = "install.ps1"
	}
	return "", fmt.Errorf("the iCast viewer runtime is not installed: run %s", installer)
}

func launchViewer(args []string) int {
	viewer, err := findViewer()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		if guiBuild != "" {
			showError("iCast is not fully installed.\n\n" + err.Error())
		}
		return 1
	}
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	has := func(prefixes ...string) bool {
		for _, a := range args {
			for _, p := range prefixes {
				if a == p || strings.HasPrefix(a, p+"=") {
					return true
				}
			}
		}
		return false
	}
	if !has("--no-audio", "--audio-codec", "--require-audio") {
		args = append(args, "--no-audio") // audio capture is not implemented yet
	}
	if has("--no-window") && !has("--no-control", "-n") {
		args = append(args, "--no-control") // nothing can be clicked without a window
	}
	environ := append(os.Environ(), "ADB="+self, "ICAST_ADB=1")
	cmd := exec.Command(viewer, args...)
	cmd.Env = environ
	if guiBuild == "" {
		// The viewer occasionally dies with an access violation while starting in
		// --no-window mode (never with a window). It happens before anything is recorded,
		// so starting it again is safe.
		for attempt := 1; ; attempt++ {
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, newLineFilter(os.Stdout), newLineFilter(os.Stderr)
			began := time.Now()
			err := cmd.Run()
			if err == nil {
				return 0
			}
			ee, ok := err.(*exec.ExitError)
			if !ok {
				fmt.Fprintln(os.Stderr, "error:", err)
				return 1
			}
			crashed := uint32(ee.ExitCode()) == 0xC0000005
			if crashed && has("--no-window") && time.Since(began) < 5*time.Second && attempt < 4 {
				fmt.Fprintln(os.Stderr, "[icast] the viewer crashed while starting; trying again")
				time.Sleep(500 * time.Millisecond)
				cmd = exec.Command(viewer, args...)
				cmd.Env = environ
				continue
			}
			return ee.ExitCode()
		}
	}
	// Windowless launcher (double-click / pinned shortcut): no console anywhere, output
	// goes to a log file, and a failure is shown in a dialog.
	logPath := filepath.Join(os.TempDir(), "icast.log")
	logf, _ := os.Create(logPath)
	if logf != nil {
		defer logf.Close()
		cmd.Stdout, cmd.Stderr = newLineFilter(logf), newLineFilter(logf)
	}
	hideConsole(cmd)
	if err := cmd.Run(); err != nil {
		tail := ""
		if b, e := os.ReadFile(logPath); e == nil {
			lines := strings.Split(strings.TrimSpace(string(b)), "\n")
			if len(lines) > 8 {
				lines = lines[len(lines)-8:]
			}
			tail = strings.Join(lines, "\n")
		}
		showError("iCast could not start mirroring.\n\n" + tail + "\n\nFull log: " + logPath)
		return 1
	}
	return 0
}

// lineFilter drops the viewer runtime's start-up banner ("<name> <version> <url>") and its
// device-list lines, so the console shows iCast's own output.
type lineFilter struct {
	w   io.Writer
	buf []byte
}

var bannerLine = regexp.MustCompile(`^\S+ \d+\.\d+(\.\d+)? <https?://\S+>\s*$`)

func newLineFilter(w io.Writer) io.Writer { return &lineFilter{w: w} }

func (f *lineFilter) Write(p []byte) (int, error) {
	f.buf = append(f.buf, p...)
	for {
		i := bytes.IndexByte(f.buf, '\n')
		if i < 0 {
			break
		}
		line := f.buf[:i+1]
		text := bytes.TrimRight(line, "\r\n")
		if !bannerLine.Match(text) && !bytes.Contains(text, []byte("ADB device found")) && !bytes.HasPrefix(text, []byte("INFO:     --> ")) {
			if _, err := f.w.Write(line); err != nil {
				return len(p), err
			}
		}
		f.buf = f.buf[i+1:]
	}
	return len(p), nil
}
