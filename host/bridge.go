package main

// The bridge speaks the viewer runtime's server protocol (version 4.1) on one side and
// a device backend on the other.

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// session is a running device-side server (real iPhone or the local mock).
type session interface {
	input
	Name() string
	Codec() string // "h264" or "h265"
	Size() (int, int)
	readPacket() (pts uint64, flags uint32, payload []byte, err error)
	readClipboard() (string, error) // blocks until the device reports a clipboard value
	Close()
}

func (ds *deviceSession) Name() string     { return ds.name }
func (ds *deviceSession) Codec() string    { return "h264" }
func (ds *deviceSession) Size() (int, int) { return ds.Width, ds.Height }

func (ds *deviceSession) readClipboard() (string, error) {
	for {
		hdr := make([]byte, 5)
		if _, err := io.ReadFull(ds.Control, hdr); err != nil {
			return "", err
		}
		n := binary.BigEndian.Uint32(hdr[1:])
		if hdr[0] != 1 || n > 1<<20 {
			return "", fmt.Errorf("unexpected device message %d", hdr[0])
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(ds.Control, b); err != nil {
			return "", err
		}
		return string(b), nil
	}
}

func atoiDefault(s string, def int) int {
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n
	}
	return def
}

// runBridge is what the viewer's `adb shell ... app_process ...` request becomes.
// It blocks for the lifetime of the mirroring session.
func runBridge(serial string, params map[string]string, viewerPort int) error {
	logw := os.Stderr
	wantVideo := params["video"] != "false"
	wantAudio := params["audio"] != "false"
	wantControl := params["control"] != "false"

	opts := serverOpts{
		MaxSize:   atoiDefault(params["max_size"], 0),
		Fps:       atoiDefault(params["max_fps"], 60),
		Bitrate:   atoiDefault(params["video_bit_rate"], 8000000),
		Clipboard: params["clipboard_autosync"] != "false",
		NoWake:    params["power_on"] == "false",
	}

	s, err := openSession(serial, opts, logw)
	if err != nil {
		return err
	}
	defer s.Close()
	w, h := s.Size()
	fmt.Fprintf(logw, "[icast] device ready: %s %dx%d\n", s.Name(), w, h)

	// The viewer is listening (reverse tunnel); connect once per enabled stream, in order.
	dial := func() (net.Conn, error) {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", viewerPort), 5*time.Second)
		if err == nil {
			c.(*net.TCPConn).SetNoDelay(true)
		}
		return c, err
	}
	var videoC, audioC, controlC net.Conn
	if wantVideo {
		if videoC, err = dial(); err != nil {
			return err
		}
		defer videoC.Close()
	}
	if wantAudio {
		if audioC, err = dial(); err != nil {
			return err
		}
		defer audioC.Close()
	}
	if wantControl {
		if controlC, err = dial(); err != nil {
			return err
		}
		defer controlC.Close()
	}
	first := videoC
	if first == nil {
		first = audioC
	}
	if first == nil {
		first = controlC
	}
	if first == nil {
		return fmt.Errorf("the viewer requested no streams")
	}
	name := make([]byte, 64) // device name, NUL padded: becomes the window title
	copy(name[:63], "iCast - "+s.Name())
	if _, err = first.Write(name); err != nil {
		return err
	}
	if audioC != nil {
		audioC.Write([]byte{0, 0, 0, 0}) // codec id 0: audio stream disabled by the device
	}

	done := make(chan error, 3)
	var once sync.Once
	finish := func(e error) { once.Do(func() { done <- e }) }

	// Video: device packets -> the viewer's frame headers.
	go func() {
		if videoC == nil {
			for {
				if _, _, _, err := s.readPacket(); err != nil {
					finish(err)
					return
				}
			}
		}
		hdr := make([]byte, 16)
		copy(hdr[0:4], s.Codec())
		hdr[4] = 0x80 // session packet
		binary.BigEndian.PutUint32(hdr[8:], uint32(w))
		binary.BigEndian.PutUint32(hdr[12:], uint32(h))
		if _, err := videoC.Write(hdr); err != nil {
			finish(err)
			return
		}
		var base uint64
		debugPackets := 0
		if env("DEBUG") != "" {
			debugPackets = 8
		}
		for {
			pts, flags, payload, err := s.readPacket()
			if err != nil {
				finish(fmt.Errorf("device video ended: %w", err))
				return
			}
			if debugPackets > 0 {
				debugPackets--
				fmt.Fprintf(logw, "[icast] pkt flags=%d pts=%d len=%d head=% x\n", flags, pts, len(payload), payload[:min(len(payload), 6)])
			}
			var v uint64
			if flags&1 != 0 {
				v = 1 << 62 // config packet: no PTS
			} else {
				if base == 0 {
					base = pts
				}
				v = (pts - base) & (1<<61 - 1)
				if flags&2 != 0 {
					v |= 1 << 61
				}
			}
			buf := make([]byte, 12+len(payload))
			binary.BigEndian.PutUint64(buf[0:], v)
			binary.BigEndian.PutUint32(buf[8:], uint32(len(payload)))
			copy(buf[12:], payload)
			if _, err := videoC.Write(buf); err != nil {
				finish(fmt.Errorf("the viewer closed the video socket: %w", err))
				return
			}
		}
	}()

	if controlC != nil {
		tr := newTranslator(s, controlC, logw)
		go func() { finish(fmt.Errorf("control ended: %w", tr.run(controlC))) }()
		go func() {
			for {
				text, err := s.readClipboard()
				if err != nil {
					return
				}
				tr.DeviceClipboard(text)
			}
		}()
	} else if videoC != nil {
		// Without a control socket, notice the viewer quitting by watching the video socket.
		go func() {
			b := make([]byte, 1)
			_, err := videoC.Read(b)
			finish(fmt.Errorf("the viewer closed: %v", err))
		}()
	}

	err = <-done
	fmt.Fprintln(logw, "[icast] session over:", err)
	return nil
}

// sshReachable reports whether something listens on a usual SSH port of the device,
// which in practice means it is jailbroken.
func sshReachable(dev muxDevice) bool {
	for _, port := range []int{22, 44, 2222} {
		if c, err := muxConnect(dev.ID, port); err == nil {
			c.Close()
			return true
		}
	}
	return false
}

// backendOrder decides which backends to try for a device, best first.
//
//	jailbreak   the iCast server pushed over SSH (jailbroken devices, any iOS 14+)
//	coredevice  Apple's developer screen and input services (stock, iOS 27+)
//	wda         a UI-automation helper app on the device (stock, iOS 26 and older)
func backendOrder(jailbroken bool, major int) []string {
	var order []string
	if jailbroken {
		order = append(order, "jailbreak")
	}
	if major >= 27 || major == 0 {
		order = append(order, "coredevice", "wda")
	} else {
		order = append(order, "wda")
	}
	return order
}

func describeBackend(dev muxDevice, info deviceInfo) string {
	order := backendOrder(sshReachable(dev), info.Major())
	notes := map[string]string{
		"jailbreak":  "jailbreak (SSH found; full speed, nothing installed)",
		"coredevice": "coredevice (stock iOS 27+; needs Developer Mode, and the installer run with -Stock / --stock)",
		"wda":        "wda (stock; needs the UI-automation helper app running on the device)",
	}
	return notes[order[0]]
}

// openSession identifies the connected device and starts the best backend for it.
// ICAST_BACKEND (jailbreak, coredevice or wda) forces one.
func openSession(serial string, opts serverOpts, logw io.Writer) (session, error) {
	if env("MOCK") != "" {
		return startMock(opts)
	}
	starters := map[string]func(muxDevice) (session, error){
		"jailbreak":  func(d muxDevice) (session, error) { return startDevice(d, opts, logw) },
		"coredevice": func(d muxDevice) (session, error) { return startCoreDevice(d.Serial, opts, logw) },
		"wda":        func(d muxDevice) (session, error) { return startWDA(d, opts, logw) },
	}
	var dev muxDevice
	var info deviceInfo
	var order []string
	want := strings.ToLower(env("BACKEND"))
	if (want == "coredevice" && env("COREDEVICE_URL") != "") || (want == "wda" && env("WDA_URL") != "") {
		order = []string{want} // a server that is already running (or a simulator); no device lookup
		dev.Serial = serial
	} else {
		var err error
		if dev, err = muxPick(serial); err != nil {
			return nil, err
		}
		if info, err = lockdownInfo(dev); err != nil {
			fmt.Fprintf(logw, "[icast] could not read device details (%v); trying every backend\n", err)
		} else {
			fmt.Fprintf(logw, "[icast] device: %s\n", info)
		}
		order = backendOrder(sshReachable(dev), info.Major())
		if want != "" && want != "auto" {
			if starters[want] == nil {
				return nil, fmt.Errorf("unknown backend %q (use jailbreak, coredevice or wda)", want)
			}
			order = []string{want}
		}
	}
	var errs []string
	for _, name := range order {
		s, err := starters[name](dev)
		if err == nil {
			fmt.Fprintf(logw, "[icast] backend: %s\n", name)
			if info.Name != "" {
				return namedSession{s, info.Name}, nil
			}
			return s, nil
		}
		errs = append(errs, name+": "+err.Error())
	}
	what := "the device"
	if info.Version != "" {
		what = info.String()
	}
	return nil, fmt.Errorf("could not start mirroring for %s:\n  %s", what, strings.Join(errs, "\n  "))
}

// namedSession shows the device's own name in the window title.
type namedSession struct {
	session
	name string
}

func (n namedSession) Name() string { return n.name }
