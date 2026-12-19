package main

// iCast - mirror and control an iPhone or iPad from a Windows PC.
//
//   icast-cli [options]            mirror and control the connected device in a window
//   icast-cli devices              list connected devices
//   icast-cli probe <info|frame|encode> [server args]   run a diagnostic on the device
//
// The window is drawn by the viewer runtime that install.ps1 sets up. The viewer reaches
// its device through an `adb` executable; iCast points it at itself instead (ADB env var),
// answers the few commands it issues, and bridges its sockets to the device.

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

func main() {
	if os.Getenv("ICAST_ADB") == "1" {
		os.Exit(adbMain(os.Args[1:]))
	}
	args := os.Args[1:]
	if len(args) > 0 {
		switch args[0] {
		case "devices":
			os.Exit(cmdDevices())
		case "probe":
			os.Exit(cmdProbe(args[1:]))
		case "input":
			os.Exit(cmdInput(args[1:]))
		case "install":
			os.Exit(cmdInstall())
		case "mock-coredevice":
			os.Exit(cmdMockCoreDevice(args[1:]))
		case "mock-wda":
			os.Exit(cmdMockWDA(args[1:]))
		}
	}
	for _, a := range args {
		switch a {
		case "-h", "--help":
			printUsage()
			os.Exit(0)
		case "-v", "--version":
			fmt.Println("iCast", version)
			os.Exit(0)
		}
	}
	os.Exit(launchViewer(args))
}

// env reads the setting ICAST_<name>.
func env(name string) string { return os.Getenv("ICAST_" + name) }

const version = "1.0.0"

func printUsage() {
	fmt.Print(`iCast ` + version + ` - mirror and control an iPhone or iPad over USB

Usage (the command is icast-cli on Windows and icast on macOS and Linux):
  icast-cli [options]          open the mirror window for the connected device
  icast-cli devices            list connected devices and how iCast will reach each one
  icast-cli input <action>     tap X Y | swipe X0 Y0 X1 Y1 [ms] | home | text STRING | keycode N
  icast-cli probe <name>       diagnostics on a jailbroken device (info, frame, encode)
  icast-cli install            create the Start menu shortcut (Windows)

Common options:
  -s <udid>                    choose the device when several are connected
  -m, --max-size <px>          limit the longer side of the video
  --max-fps <n>                limit the frame rate
  -b, --video-bit-rate <bps>   video bit rate (default 8M)
  -r, --record <file.mp4|mkv>  record the screen to a file
  --no-window                  no window (use with --record)
  --time-limit <s>             stop after this many seconds
  --always-on-top, -f/--fullscreen, --window-x/-y/-width/-height, --window-borderless
  -n, --no-control             view only
  --print-fps                  show the frame rate
`)
}

func cmdDevices() int {
	devs, err := muxListDevices()
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	if len(devs) == 0 {
		fmt.Println("no devices")
	}
	for _, d := range devs {
		if d.Conn != "USB" {
			continue
		}
		info, err := lockdownInfo(d)
		if err != nil {
			fmt.Printf("%s\t(could not identify: %v)\n", d.Serial, err)
			continue
		}
		fmt.Printf("%s\t%s\n\tbackend: %s\n", d.Serial, info, describeBackend(d, info))
	}
	return 0
}

func cmdProbe(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: icast-cli probe <info|frame|encode|sh> [args] [-o file]")
		return 64
	}
	outFile := ""
	var rest []string
	for i := 0; i < len(args); i++ {
		if args[i] == "-o" && i+1 < len(args) {
			outFile = args[i+1]
			i++
		} else {
			rest = append(rest, args[i])
		}
	}
	dev, err := muxPick(env("SERIAL"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	var stdout, stderr string
	if rest[0] == "sh" {
		// Read-only helper for inspecting the phone during development.
		c, e := sshConnect(dev)
		if e != nil {
			fmt.Fprintln(os.Stderr, "error:", e)
			return 1
		}
		defer c.Close()
		stdout, stderr, err = sshOutput(c, strings.Join(rest[1:], " "), nil)
	} else {
		stdout, stderr, err = runProbe(dev, "--probe "+strings.Join(rest, " "))
	}
	fmt.Fprint(os.Stderr, stderr)
	if outFile != "" {
		if werr := os.WriteFile(outFile, []byte(stdout), 0o644); werr != nil {
			fmt.Fprintln(os.Stderr, "error:", werr)
			return 1
		}
		fmt.Printf("wrote %d bytes to %s\n", len(stdout), outFile)
	} else {
		fmt.Print(stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "probe failed:", err)
		return 1
	}
	return 0
}

// cmdInput injects input without a window, like `adb shell input`:
//
//	icast-cli input tap X Y | swipe X0 Y0 X1 Y1 [ms] | home | key PAGE USAGE | text STRING
//
// Coordinates are fractions of the screen (0..1).
func cmdInput(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: icast-cli input tap X Y | swipe X0 Y0 X1 Y1 [ms] | home | key PAGE USAGE | text STRING")
		return 64
	}
	dev, err := muxPick(env("SERIAL"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	ds, err := startDevice(dev, serverOpts{MaxSize: 640, Fps: 10, Bitrate: 500000, Clipboard: true, NoWake: true}, os.Stderr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	defer ds.Close()
	go func() { // keep the video pipe drained
		for {
			if _, _, _, err := ds.readPacket(); err != nil {
				return
			}
		}
	}()
	f := func(i int) float64 {
		var v float64
		if i < len(args) {
			fmt.Sscanf(args[i], "%g", &v)
		}
		return v
	}
	tr := newTranslator(ds, io.Discard, os.Stderr)
	switch args[0] {
	case "tap":
		ds.Touch(0, 0, f(1), f(2))
		time.Sleep(60 * time.Millisecond)
		ds.Touch(1, 0, f(1), f(2))
	case "swipe":
		ms := 250.0
		if len(args) > 5 {
			ms = f(5)
		}
		tr.swipe(f(1), f(2), f(3), f(4), time.Duration(ms)*time.Millisecond)
	case "home":
		tr.press(pageConsumer, usageHome)
	case "key":
		var page, usage uint64
		if len(args) > 2 {
			fmt.Sscanf(args[1], "%v", &page)
			fmt.Sscanf(args[2], "%v", &usage)
		}
		tr.press(uint16(page), uint16(usage))
	case "text":
		tr.typeText(strings.Join(args[1:], " "))
	case "keycode": // an Android-style keycode, as the viewer sends it (3 home, 4 back, 187 app switch, 24/25 volume)
		var code uint32
		if len(args) > 1 {
			fmt.Sscanf(args[1], "%d", &code)
		}
		tr.keycode(0, code)
		time.Sleep(300 * time.Millisecond)
		tr.keycode(1, code)
	case "clipget":
		ds.RequestClipboard()
		got := make(chan string, 1)
		go func() {
			if t, err := ds.readClipboard(); err == nil {
				got <- t
			}
		}()
		select {
		case t := <-got:
			fmt.Print(t)
		case <-time.After(3 * time.Second):
			fmt.Fprintln(os.Stderr, "no clipboard reply from the device")
			return 1
		}
		return 0
	case "clipset":
		ds.SetClipboard(strings.Join(args[1:], " "))
	default:
		fmt.Fprintln(os.Stderr, "unknown input command")
		return 64
	}
	time.Sleep(400 * time.Millisecond)
	return 0
}
