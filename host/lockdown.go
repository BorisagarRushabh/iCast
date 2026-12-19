package main

// Device identification through lockdownd (device port 62078). The basic values read
// here are available on any iPhone or iPad that is plugged in, before pairing and with
// no jailbreak, so the right backend can be chosen for whatever is connected.

import (
	"encoding/binary"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type deviceInfo struct {
	Serial  string
	Name    string // user-visible name, e.g. "Alex's iPhone"
	Model   string // e.g. "iPhone14,5"
	Class   string // "iPhone", "iPad", "iPod"
	Version string // e.g. "17.5.1"
	Build   string
}

// Major returns the leading number of the OS version (0 if unknown).
func (d deviceInfo) Major() int {
	n, _ := strconv.Atoi(strings.SplitN(d.Version, ".", 2)[0])
	return n
}

func (d deviceInfo) OSName() string {
	if d.Class == "iPad" && d.Major() >= 13 {
		return "iPadOS"
	}
	return "iOS"
}

func (d deviceInfo) String() string {
	name := d.Name
	if name == "" {
		name = d.Class
	}
	return fmt.Sprintf("%s (%s, %s %s)", name, d.Model, d.OSName(), d.Version)
}

var reStringValue = regexp.MustCompile(`<key>([A-Za-z]+)</key>\s*<string>([^<]*)</string>`)

func xmlUnescape(s string) string {
	return strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">", "&apos;", "'", "&quot;", `"`).Replace(s)
}

// lockdownInfo asks the device to describe itself.
func lockdownInfo(dev muxDevice) (deviceInfo, error) {
	info := deviceInfo{Serial: dev.Serial}
	c, err := muxConnect(dev.ID, 62078)
	if err != nil {
		return info, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	req := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` +
		`<plist version="1.0"><dict><key>Label</key><string>icast</string>` +
		`<key>Request</key><string>GetValue</string></dict></plist>`
	hdr := make([]byte, 4)
	binary.BigEndian.PutUint32(hdr, uint32(len(req)))
	if _, err := c.Write(append(hdr, req...)); err != nil {
		return info, err
	}
	if _, err := io.ReadFull(c, hdr); err != nil {
		return info, err
	}
	n := binary.BigEndian.Uint32(hdr)
	if n > 4<<20 {
		return info, fmt.Errorf("lockdown: oversized reply")
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(c, body); err != nil {
		return info, err
	}
	for _, m := range reStringValue.FindAllStringSubmatch(string(body), -1) {
		v := cleanText(xmlUnescape(m[2]))
		switch m[1] {
		case "DeviceName":
			info.Name = v
		case "ProductType":
			info.Model = v
		case "DeviceClass":
			info.Class = v
		case "ProductVersion":
			info.Version = v
		case "BuildVersion":
			info.Build = v
		}
	}
	if info.Version == "" {
		return info, fmt.Errorf("lockdown: the device did not report its OS version")
	}
	return info, nil
}

// cleanText makes a string that came from the device safe to print or show: control
// characters and text-direction overrides are removed and the length is capped.
func cleanText(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
		case r >= 0x202a && r <= 0x202e, r >= 0x2066 && r <= 0x2069, r == 0x200e, r == 0x200f:
		default:
			out = append(out, r)
		}
		if len(out) >= 64 {
			break
		}
	}
	return string(out)
}
