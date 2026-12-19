package main

// Backend for stock (not jailbroken) devices on iOS / iPadOS 26 and older.
//
// These versions have no built-in way to inject input, so this backend talks to
// a UI-automation helper app (WDA), which must already be installed and
// running on the device. WDA serves its HTTP API on device port 8100 and an MJPEG screen
// stream on port 9100; both are reached through the USB cable.
//
// Limits that come from WDA itself, not from this code:
//   - Video is MJPEG re-encoded to H.264 on the PC: lower frame rate and more lag.
//   - Touches are not live. WDA performs whole gestures, so a click or drag is sent when
//     the mouse button is released.
//   - No clipboard, and one finger only.
//
// NOT YET VERIFIED ON A REAL DEVICE. Tested against a simulated WDA (mock_wda.go).

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image/jpeg"
	"io"
	"math"
	"net"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type wdaSession struct {
	api      string // base URL of the WDA HTTP API
	client   *http.Client
	sid      string
	ptW, ptH float64 // screen size in points, the unit WDA gestures use
	w, h     int     // encoded video size

	ff      *exec.Cmd
	mjpeg   io.ReadCloser
	pkts    chan packet
	started time.Time

	mu     sync.Mutex
	path   []wdaPoint // the gesture being drawn with the mouse
	shift  bool
	cmd    bool
	work   chan func()
	closed chan struct{}
	once   sync.Once
}

type wdaPoint struct {
	x, y float64
	t    time.Time
}

func startWDA(dev muxDevice, o serverOpts, logw io.Writer) (session, error) {
	s := &wdaSession{pkts: make(chan packet, 8), work: make(chan func(), 64), closed: make(chan struct{})}
	s.started = time.Now()
	s.api = strings.TrimRight(env("WDA_URL"), "/")
	mjpegURL := env("WDA_MJPEG_URL")
	transport := &http.Transport{}
	if s.api == "" {
		// Reach the device's ports through usbmux; the host part of the URL is ignored.
		s.api = "http://wda.device:8100"
		mjpegURL = "http://wda.device:9100"
		transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			port := 8100
			if strings.HasSuffix(addr, ":9100") {
				port = 9100
			}
			return muxConnect(dev.ID, port)
		}
	}
	s.client = &http.Client{Transport: transport}
	fail := func(err error) (session, error) { s.Close(); return nil, err }

	var status struct {
		Value json.RawMessage `json:"value"`
	}
	if err := s.call("GET", "/status", nil, &status, 4*time.Second); err != nil {
		return fail(fmt.Errorf("the UI-automation helper app is not answering on the device. On stock iOS 26 and "+
			"older, iCast needs it installed (signed with your Apple ID) and running: %w", err))
	}
	var created struct {
		SessionID string `json:"sessionId"`
		Value     struct {
			SessionID string `json:"sessionId"`
		} `json:"value"`
	}
	body := map[string]any{"capabilities": map[string]any{"alwaysMatch": map[string]any{}}}
	if err := s.call("POST", "/session", body, &created, 20*time.Second); err != nil {
		return fail(fmt.Errorf("could not open a the helper app session: %w", err))
	}
	if s.sid = created.Value.SessionID; s.sid == "" {
		s.sid = created.SessionID
	}
	if s.sid == "" {
		return fail(fmt.Errorf("the helper app did not return a session id"))
	}
	fps := o.Fps
	if fps <= 0 || fps > 30 {
		fps = 30
	}
	// Do not wait for the app to go idle before each gesture, and ask for a faster stream.
	s.call("POST", s.sp("/appium/settings"), map[string]any{"settings": map[string]any{
		"mjpegServerFramerate": fps, "mjpegServerScreenshotQuality": 45, "mjpegScalingFactor": 60,
		"waitForIdleTimeout": 0, "animationCoolOffTimeout": 0,
	}}, nil, 8*time.Second)

	var size struct {
		Value struct {
			Width, Height float64
		} `json:"value"`
	}
	if err := s.call("GET", s.sp("/window/size"), nil, &size, 8*time.Second); err != nil || size.Value.Width <= 0 {
		return fail(fmt.Errorf("could not read the screen size from the helper app: %v", err))
	}
	s.ptW, s.ptH = size.Value.Width, size.Value.Height

	resp, err := s.client.Get(mjpegURL)
	if err != nil {
		return fail(fmt.Errorf("could not open the the helper app screen stream (device port 9100): %w", err))
	}
	s.mjpeg = resp.Body
	frames := bufio.NewReaderSize(resp.Body, 1<<20)
	first, err := nextJPEG(frames)
	if err != nil {
		return fail(fmt.Errorf("the the helper app screen stream sent no picture: %w", err))
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(first))
	if err != nil {
		return fail(fmt.Errorf("unreadable picture from the helper app: %w", err))
	}
	s.w, s.h = cfg.Width&^1, cfg.Height&^1

	// MJPEG -> H.264, tuned for delay rather than quality.
	s.ff = exec.Command("ffmpeg", "-loglevel", "error", "-fflags", "nobuffer", "-flags", "low_delay",
		"-probesize", "32", "-analyzeduration", "0", "-use_wallclock_as_timestamps", "1",
		"-f", "image2pipe", "-c:v", "mjpeg", "-i", "-",
		"-vf", fmt.Sprintf("scale=%d:%d", s.w, s.h), "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
		"-pix_fmt", "yuv420p", "-x264-params", "aud=1:keyint=60:repeat-headers=1", "-bsf:v", "h264_mp4toannexb",
		"-f", "h264", "-")
	hideConsole(s.ff)
	in, err := s.ff.StdinPipe()
	if err != nil {
		return fail(err)
	}
	out, err := s.ff.StdoutPipe()
	if err != nil {
		return fail(err)
	}
	if err := s.ff.Start(); err != nil {
		return fail(fmt.Errorf("the wda backend needs ffmpeg: rerun the installer with -Stock (Windows) or --stock (macOS, Linux): %w", err))
	}
	go func() { // feed JPEG frames to the encoder
		defer in.Close()
		frame := first
		for {
			if _, err := in.Write(frame); err != nil {
				return
			}
			if frame, err = nextJPEG(frames); err != nil {
				return
			}
		}
	}()
	go s.pumpH264(out)
	go func() { // gestures run one at a time, in order
		for {
			select {
			case f := <-s.work:
				f()
			case <-s.closed:
				return
			}
		}
	}()
	return s, nil
}

// nextJPEG returns the next JPEG image from an MJPEG stream by scanning for its start
// and end markers, which works whatever multipart headers surround it.
func nextJPEG(r *bufio.Reader) ([]byte, error) {
	var prev byte
	for { // find SOI (FF D8)
		b, err := r.ReadByte()
		if err != nil {
			return nil, err
		}
		if prev == 0xFF && b == 0xD8 {
			break
		}
		prev = b
	}
	img := []byte{0xFF, 0xD8}
	for { // copy up to EOI (FF D9)
		chunk, err := r.ReadSlice(0xD9)
		img = append(img, chunk...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return nil, err
		}
		if n := len(img); n >= 2 && img[n-2] == 0xFF {
			return img, nil
		}
		if len(img) > 32<<20 {
			return nil, fmt.Errorf("oversized JPEG frame")
		}
	}
}

// pumpH264 splits the encoder's Annex-B output into access units (on AUD NAL units) and
// separates SPS/PPS into config packets.
func (s *wdaSession) pumpH264(r io.Reader) {
	defer close(s.pkts)
	var lastCfg []byte
	buf := make([]byte, 0, 1<<20)
	tmp := make([]byte, 64<<10)
	emit := func(au []byte) {
		var cfg, body []byte
		key := false
		for _, nal := range splitNALs(au) {
			switch t := bytes.TrimLeft(nal, "\x00")[1] & 0x1F; t {
			case 7, 8:
				cfg = append(cfg, nal...)
			case 9:
			default:
				if t == 5 {
					key = true
				}
				body = append(body, nal...)
			}
		}
		send := func(p packet) {
			select {
			case s.pkts <- p:
			case <-s.closed:
			}
		}
		if len(cfg) > 0 && !bytes.Equal(cfg, lastCfg) {
			lastCfg = cfg
			send(packet{0, 1, cfg})
		}
		if len(body) > 0 {
			var flags uint32
			if key {
				flags = 2
			}
			send(packet{uint64(time.Since(s.started).Microseconds()) + 1, flags, body})
		}
	}
	for {
		n, err := r.Read(tmp)
		buf = append(buf, tmp[:n]...)
		for len(buf) > 5 {
			i := bytes.Index(buf[5:], []byte{0, 0, 0, 1, 9})
			if i < 0 {
				break
			}
			emit(buf[:i+5])
			buf = buf[i+5:]
		}
		if err != nil {
			return
		}
	}
}

func (s *wdaSession) sp(path string) string { return "/session/" + s.sid + path }

func (s *wdaSession) call(method, path string, body, out any, timeout time.Duration) error {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, s.api+path, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return fmt.Errorf("%s %s: %s %s", method, path, resp.Status, strings.TrimSpace(string(raw[:min(len(raw), 200)])))
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func (s *wdaSession) do(f func()) {
	select {
	case s.work <- f:
	default: // WDA is far behind: drop rather than queue minutes of gestures
	}
}

func (s *wdaSession) Name() string     { return "iOS device" }
func (s *wdaSession) Codec() string    { return "h264" }
func (s *wdaSession) Size() (int, int) { return s.w, s.h }

func (s *wdaSession) readPacket() (uint64, uint32, []byte, error) {
	p, ok := <-s.pkts
	if !ok {
		return 0, 0, nil, io.EOF
	}
	return p.pts, p.flags, p.payload, nil
}

// Touch collects the path drawn while the button is held and performs it on release:
// a tap if the pointer barely moved, otherwise a drag along the same path.
func (s *wdaSession) Touch(action, finger int, x, y float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := wdaPoint{x * s.ptW, y * s.ptH, time.Now()}
	switch action {
	case 0:
		s.path = []wdaPoint{p}
	case 2:
		if len(s.path) > 0 {
			s.path = append(s.path, p)
		}
	case 1:
		if len(s.path) == 0 {
			return
		}
		path := append(s.path, p)
		s.path = nil
		first, last := path[0], path[len(path)-1]
		moved := math.Hypot(last.x-first.x, last.y-first.y)
		held := last.t.Sub(first.t)
		switch {
		case moved < 8 && held < 500*time.Millisecond:
			s.do(func() { s.tap(first.x, first.y) })
		case moved < 8:
			s.do(func() {
				s.call("POST", s.sp("/wda/touchAndHold"), map[string]any{"x": first.x, "y": first.y, "duration": held.Seconds()}, nil, 15*time.Second)
			})
		default:
			s.do(func() { s.drag(path) })
		}
	}
}

func (s *wdaSession) tap(x, y float64) {
	body := map[string]any{"x": x, "y": y}
	if err := s.call("POST", s.sp("/wda/tap"), body, nil, 15*time.Second); err != nil {
		s.call("POST", s.sp("/wda/tap/0"), body, nil, 15*time.Second) // route used by older WDA builds
	}
}

// drag replays the pointer path as one W3C pointer action, thinned to a few points.
func (s *wdaSession) drag(path []wdaPoint) {
	const maxPoints = 10
	step := (len(path) + maxPoints - 1) / maxPoints
	acts := []map[string]any{
		{"type": "pointerMove", "duration": 0, "x": path[0].x, "y": path[0].y},
		{"type": "pointerDown", "button": 0},
	}
	prev := path[0]
	for i := step; i < len(path); i += step {
		p := path[i]
		acts = append(acts, map[string]any{"type": "pointerMove", "duration": max(p.t.Sub(prev.t).Milliseconds(), 10), "x": p.x, "y": p.y})
		prev = p
	}
	last := path[len(path)-1]
	acts = append(acts, map[string]any{"type": "pointerMove", "duration": max(last.t.Sub(prev.t).Milliseconds(), 10), "x": last.x, "y": last.y})
	acts = append(acts, map[string]any{"type": "pointerUp", "button": 0})
	body := map[string]any{"actions": []map[string]any{{
		"type": "pointer", "id": "finger1", "parameters": map[string]any{"pointerType": "touch"}, "actions": acts,
	}}}
	s.call("POST", s.sp("/actions"), body, nil, 30*time.Second)
}

// hidToText maps a HID keyboard usage to the character WDA should type.
func hidToText(usage uint16, shift bool) string {
	const lower = "abcdefghijklmnopqrstuvwxyz1234567890"
	const upper = "ABCDEFGHIJKLMNOPQRSTUVWXYZ!@#$%^&*()"
	if usage >= 0x04 && usage <= 0x27 {
		if shift {
			return string(upper[usage-0x04])
		}
		return string(lower[usage-0x04])
	}
	plain := map[uint16]string{0x28: "\n", 0x2A: "\b", 0x2B: "\t", 0x2C: " ", 0x2D: "-", 0x2E: "=", 0x2F: "[", 0x30: "]",
		0x31: "\\", 0x33: ";", 0x34: "'", 0x35: "`", 0x36: ",", 0x37: ".", 0x38: "/"}
	shifted := map[uint16]string{0x2D: "_", 0x2E: "+", 0x2F: "{", 0x30: "}", 0x31: "|", 0x33: ":", 0x34: "\"", 0x35: "~",
		0x36: "<", 0x37: ">", 0x38: "?"}
	if shift {
		if v, ok := shifted[usage]; ok {
			return v
		}
	}
	return plain[usage]
}

func (s *wdaSession) Key(page, usage uint16, down bool) {
	if page == pageConsumer {
		if !down {
			return
		}
		switch usage {
		case usageHome:
			s.do(func() { s.call("POST", "/wda/homescreen", nil, nil, 15*time.Second) })
		case usageVolUp, usageVolDown:
			name := map[uint16]string{usageVolUp: "volumeUp", usageVolDown: "volumeDown"}[usage]
			s.do(func() { s.call("POST", s.sp("/wda/pressButton"), map[string]any{"name": name}, nil, 15*time.Second) })
		case usagePower:
			s.do(func() { s.call("POST", "/wda/lock", nil, nil, 15*time.Second) })
		}
		return
	}
	if page != pageKeyboard {
		return
	}
	s.mu.Lock()
	switch usage {
	case 0xE1, 0xE5:
		s.shift = down
		s.mu.Unlock()
		return
	case 0xE3, 0xE7:
		s.cmd = down
		s.mu.Unlock()
		return
	}
	shift, cmd := s.shift, s.cmd
	s.mu.Unlock()
	if !down {
		return
	}
	if cmd {
		if usage == 0x2F { // Cmd+[ is how the translator asks for Back: swipe in from the left edge
			w, h := s.ptW, s.ptH
			s.do(func() {
				s.call("POST", s.sp("/wda/dragfromtoforduration"),
					map[string]any{"fromX": 1, "fromY": h / 2, "toX": w * 0.7, "toY": h / 2, "duration": 0.1}, nil, 20*time.Second)
			})
		}
		return
	}
	if text := hidToText(usage, shift); text != "" {
		s.do(func() {
			s.call("POST", s.sp("/wda/keys"), map[string]any{"value": []string{text}}, nil, 20*time.Second)
		})
	}
}

// WDA can only reach the pasteboard while it is the foreground app, so clipboard sync is
// not offered on this backend.
func (s *wdaSession) SetClipboard(text string) {}
func (s *wdaSession) RequestClipboard()        {}
func (s *wdaSession) RequestKeyframe()         {}

func (s *wdaSession) readClipboard() (string, error) {
	<-s.closed
	return "", io.EOF
}

func (s *wdaSession) Close() {
	s.once.Do(func() {
		close(s.closed)
		if s.mjpeg != nil {
			s.mjpeg.Close()
		}
		if s.ff != nil && s.ff.Process != nil {
			s.ff.Process.Kill()
			s.ff.Wait()
		}
		if s.sid != "" {
			s.call("DELETE", "/session/"+s.sid, nil, nil, 3*time.Second)
		}
	})
}
