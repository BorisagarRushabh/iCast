package main

// Minimal usbmux client. On Windows, Apple Mobile Device Service exposes usbmuxd on
// 127.0.0.1:27015; elsewhere it is the /var/run/usbmuxd unix socket. This is the iOS
// equivalent of adb for Android: device listing and a raw pipe to a device port.

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

type muxDevice struct {
	ID     int
	Serial string
	Conn   string // "USB" or "Network"
}

func muxDial() (net.Conn, error) {
	if addr := os.Getenv("USBMUXD_SOCKET_ADDRESS"); addr != "" {
		if strings.HasPrefix(addr, "/") {
			return net.DialTimeout("unix", addr, 3*time.Second)
		}
		return net.DialTimeout("tcp", addr, 3*time.Second)
	}
	if runtime.GOOS == "windows" {
		return net.DialTimeout("tcp", "127.0.0.1:27015", 3*time.Second)
	}
	return net.DialTimeout("unix", "/var/run/usbmuxd", 3*time.Second)
}

func muxSend(c net.Conn, body string) error {
	payload := `<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n" +
		`<plist version="1.0"><dict>` +
		`<key>ClientVersionString</key><string>icast</string>` +
		`<key>ProgName</key><string>icast</string>` +
		`<key>kLibUSBMuxVersion</key><integer>3</integer>` +
		body + `</dict></plist>`
	hdr := make([]byte, 16)
	binary.LittleEndian.PutUint32(hdr[0:], uint32(16+len(payload)))
	binary.LittleEndian.PutUint32(hdr[4:], 1) // protocol version
	binary.LittleEndian.PutUint32(hdr[8:], 8) // plist message
	binary.LittleEndian.PutUint32(hdr[12:], 1)
	_, err := c.Write(append(hdr, payload...))
	return err
}

func muxRecv(c net.Conn) (string, error) {
	hdr := make([]byte, 16)
	if _, err := io.ReadFull(c, hdr); err != nil {
		return "", err
	}
	n := binary.LittleEndian.Uint32(hdr[0:])
	if n < 16 || n > 4<<20 {
		return "", fmt.Errorf("usbmux: bad message length %d", n)
	}
	body := make([]byte, n-16)
	if _, err := io.ReadFull(c, body); err != nil {
		return "", err
	}
	return string(body), nil
}

var (
	reSerial   = regexp.MustCompile(`<key>SerialNumber</key>\s*<string>([^<]+)</string>`)
	reDevID    = regexp.MustCompile(`<key>DeviceID</key>\s*<integer>(\d+)</integer>`)
	reConnType = regexp.MustCompile(`<key>ConnectionType</key>\s*<string>([^<]+)</string>`)
	reNumber   = regexp.MustCompile(`<key>Number</key>\s*<integer>(\d+)</integer>`)
)

func muxListDevices() ([]muxDevice, error) {
	c, err := muxDial()
	if err != nil {
		hint := "is usbmuxd installed and running? (sudo systemctl start usbmuxd)"
		switch runtime.GOOS {
		case "windows":
			hint = "is Apple's device support installed? Rerun install.ps1"
		case "darwin":
			hint = "is the device plugged in and unlocked?"
		}
		return nil, fmt.Errorf("cannot reach the Apple device service (%s): %w", hint, err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if err := muxSend(c, `<key>MessageType</key><string>ListDevices</string>`); err != nil {
		return nil, err
	}
	resp, err := muxRecv(c)
	if err != nil {
		return nil, err
	}
	var out []muxDevice
	// Each device has one <key>Properties</key> dict holding its id, serial and transport.
	for _, seg := range strings.Split(resp, "<key>Properties</key>")[1:] {
		s := reSerial.FindStringSubmatch(seg)
		d := reDevID.FindStringSubmatch(seg)
		if s == nil || d == nil {
			continue
		}
		id, _ := strconv.Atoi(d[1])
		conn := "USB"
		if t := reConnType.FindStringSubmatch(seg); t != nil {
			conn = t[1]
		}
		serial := strings.Map(func(r rune) rune { // UDIDs are hex digits and dashes
			if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') || r == '-' {
				return r
			}
			return -1
		}, s[1])
		if serial == "" {
			continue
		}
		out = append(out, muxDevice{ID: id, Serial: serial, Conn: conn})
	}
	return out, nil
}

// muxPick returns the device matching serial (or the only USB device when serial is empty).
func muxPick(serial string) (muxDevice, error) {
	devs, err := muxListDevices()
	if err != nil {
		return muxDevice{}, err
	}
	var usb []muxDevice
	for _, d := range devs {
		if serial != "" && d.Serial == serial && d.Conn == "USB" {
			return d, nil
		}
		if d.Conn == "USB" {
			usb = append(usb, d)
		}
	}
	if serial != "" {
		return muxDevice{}, fmt.Errorf("device %s not found over USB", serial)
	}
	if len(usb) == 0 {
		return muxDevice{}, fmt.Errorf("no iPhone connected over USB (unlock it and tap Trust)")
	}
	if len(usb) > 1 {
		return muxDevice{}, fmt.Errorf("%d devices connected; pick one with -s <udid>", len(usb))
	}
	return usb[0], nil
}

// muxConnect opens a raw TCP pipe to a port on the device (the `adb forward` equivalent).
func muxConnect(deviceID, port int) (net.Conn, error) {
	c, err := muxDial()
	if err != nil {
		return nil, err
	}
	swapped := ((port << 8) & 0xFF00) | (port >> 8) // usbmux wants the port in network order
	c.SetDeadline(time.Now().Add(5 * time.Second))
	err = muxSend(c, fmt.Sprintf(`<key>MessageType</key><string>Connect</string>`+
		`<key>DeviceID</key><integer>%d</integer><key>PortNumber</key><integer>%d</integer>`, deviceID, swapped))
	if err != nil {
		c.Close()
		return nil, err
	}
	resp, err := muxRecv(c)
	if err != nil {
		c.Close()
		return nil, err
	}
	m := reNumber.FindStringSubmatch(resp)
	if m == nil || m[1] != "0" {
		c.Close()
		code := "?"
		if m != nil {
			code = m[1]
		}
		return nil, fmt.Errorf("usbmux: connect to device port %d refused (code %s)", port, code)
	}
	c.SetDeadline(time.Time{})
	return c, nil
}
