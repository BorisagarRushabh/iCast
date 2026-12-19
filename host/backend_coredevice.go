package main

// Backend for stock (not jailbroken) devices on iOS / iPadOS 27 and later.
//
// Apple's developer services can stream the screen and accept input on these versions.
// An open-source Python package implements them and ships a local viewer
// server (`developer core-device display serve-web`). This backend runs that server and
// is a client of its HTTP interface: it reads the HEVC stream and posts touches, keys
// and button presses. The device needs Developer Mode on; nothing is installed on it.
//
// NOT YET VERIFIED ON A REAL DEVICE. It is tested against a simulated server
// (see mock_coredevice.go) that follows the server's source as of its version 11.78.

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type coreDeviceSession struct {
	base     string
	password string
	client   *http.Client
	proc     *exec.Cmd
	stream   io.ReadCloser
	br       *bufio.Reader

	w, h      int
	config    []byte   // current VPS+SPS+PPS, Annex-B
	pending   []packet // packets queued ahead of the next read
	sentFirst bool

	mu      sync.Mutex
	keys    map[uint16]bool
	active  int // finger currently driving the single touch point, -1 if none
	inputQ  chan inputReq
	clip    chan string
	closed  chan struct{}
	once    sync.Once
	started time.Time
}

type packet struct {
	pts     uint64
	flags   uint32
	payload []byte
}

type inputReq struct {
	path string
	body any
	move bool // a touch move: may be dropped if newer input is already waiting
}

func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 18080
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// coreDeviceCommand returns the command that runs the iOS 27 helper, or nil if it is
// not installed. The installer (with -Stock / --stock) installs it and records the
// command in coredevice-cmd.txt, one argument per line; ICAST_COREDEVICE_CMD overrides it.
func coreDeviceCommand() []string {
	if p := env("COREDEVICE_CMD"); p != "" {
		return strings.Fields(p)
	}
	if h := icastHome(); h != "" {
		b, err := os.ReadFile(filepath.Join(h, "coredevice-cmd.txt"))
		if err != nil {
			return nil
		}
		var argv []string
		for _, line := range strings.Split(string(b), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				argv = append(argv, line)
			}
		}
		if len(argv) > 0 {
			return argv
		}
	}
	return nil
}

// pythonBootstrap runs a Python module with its arguments taken from argv, except the
// password, which it reads from stdin, so it never appears in the process list.
const pythonBootstrap = `import runpy, sys
pw = sys.stdin.readline().strip()
mod = sys.argv[1]
sys.argv = [mod] + sys.argv[2:] + ["--password", pw]
runpy.run_module(mod, run_name="__main__", alter_sys=True)`

func startCoreDevice(serial string, o serverOpts, logw io.Writer) (session, error) {
	s := &coreDeviceSession{
		client: &http.Client{},
		keys:   map[uint16]bool{},
		active: -1,
		inputQ: make(chan inputReq, 256),
		clip:   make(chan string, 4),
		closed: make(chan struct{}),
	}
	s.started = time.Now()
	if url := env("COREDEVICE_URL"); url != "" {
		s.base = strings.TrimRight(url, "/") // an already running server (or the mock)
	} else {
		tool := coreDeviceCommand()
		if tool == nil {
			return nil, fmt.Errorf("stock devices on iOS 27+ need the iOS 27 helper: rerun the installer with -Stock (Windows) or --stock (macOS, Linux)")
		}
		port := freePort()
		// The server can watch and drive the device, so it gets a random password: other
		// programs on this PC cannot use it even though it listens on loopback.
		s.password = randHex(16)
		args := []string{"developer", "core-device", "display", "serve-web",
			"--http-port", fmt.Sprint(port), "--no-audio"}
		if serial != "" {
			args = append(args, "--udid", serial)
		}
		viaStdin := len(tool) == 3 && tool[1] == "-m" // "<python> -m <module>" as the installer writes it
		if viaStdin {
			s.proc = exec.Command(tool[0], append([]string{"-c", pythonBootstrap, tool[2]}, args...)...)
			s.proc.Stdin = strings.NewReader(s.password + "\n")
		} else {
			s.proc = exec.Command(tool[0], append(append(tool[1:], args...), "--password", s.password)...)
		}
		s.proc.Stdout, s.proc.Stderr = logw, logw
		hideConsole(s.proc)
		if err := s.proc.Start(); err != nil {
			return nil, fmt.Errorf("could not start the iOS 27 helper: %w", err)
		}
		s.base = fmt.Sprintf("http://127.0.0.1:%d", port)
	}
	fail := func(err error) (session, error) { s.Close(); return nil, err }

	// The tunnel and the device's encoder take a few seconds to come up.
	var cfg struct {
		Description string `json:"description"`
	}
	deadline := time.Now().Add(45 * time.Second)
	for {
		resp, err := s.get("/codec")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == 200 && json.Unmarshal(body, &cfg) == nil && cfg.Description != "" {
				break
			}
		}
		if s.proc != nil && s.proc.ProcessState != nil {
			return fail(fmt.Errorf("the iOS 27 helper exited; the device needs iOS 27+, Developer Mode on and the developer image mounted"))
		}
		if time.Now().After(deadline) {
			return fail(fmt.Errorf("the device did not start its screen stream within 45s (iOS 27+, Developer Mode and a mounted developer image are required)"))
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err := s.setConfig(cfg.Description); err != nil {
		return fail(err)
	}

	resp, err := s.get("/stream.bin")
	if err != nil {
		return fail(err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return fail(fmt.Errorf("stream request failed: %s", resp.Status))
	}
	s.stream = resp.Body
	s.br = bufio.NewReaderSize(resp.Body, 1<<20)
	go s.inputLoop()
	return s, nil
}

// setConfig installs new parameter sets from a base64 hvcC record.
func (s *coreDeviceSession) setConfig(descriptionB64 string) error {
	hvcc, err := base64.StdEncoding.DecodeString(descriptionB64)
	if err != nil {
		return fmt.Errorf("bad decoder description: %w", err)
	}
	sets, err := hvccParameterSets(hvcc)
	if err != nil {
		return err
	}
	for _, n := range sets {
		if hevcNalType(n) == hevcNalSPS {
			if s.w, s.h, err = hevcSPSSize(n); err != nil {
				return err
			}
		}
	}
	if s.w == 0 {
		return fmt.Errorf("no SPS in the decoder description")
	}
	s.config = annexB(sets...)
	return nil
}

func (s *coreDeviceSession) Name() string     { return "iOS device" }
func (s *coreDeviceSession) Codec() string    { return "h265" }
func (s *coreDeviceSession) Size() (int, int) { return s.w, s.h }

// readPacket turns the server's framed messages into config / frame packets.
// Framing: u32 length, u8 type, body. Types 0 (key), 1 (delta) and 2 (key, reset) carry
// an access unit as length-prefixed NAL units; 3 is a new decoder config (JSON).
func (s *coreDeviceSession) readPacket() (uint64, uint32, []byte, error) {
	for {
		if len(s.pending) > 0 {
			p := s.pending[0]
			s.pending = s.pending[1:]
			return p.pts, p.flags, p.payload, nil
		}
		if !s.sentFirst {
			s.sentFirst = true
			return 0, 1, s.config, nil
		}
		hdr := make([]byte, 5)
		if _, err := io.ReadFull(s.br, hdr); err != nil {
			return 0, 0, nil, err
		}
		n := binary.BigEndian.Uint32(hdr)
		if n < 1 || n > 16<<20 {
			return 0, 0, nil, fmt.Errorf("bad stream message length %d", n)
		}
		body := make([]byte, n-1)
		if _, err := io.ReadFull(s.br, body); err != nil {
			return 0, 0, nil, err
		}
		switch hdr[4] {
		case 0, 1, 2:
			nals, err := splitLengthPrefixed(body)
			if err != nil {
				return 0, 0, nil, err
			}
			var params, slices [][]byte
			for _, nal := range nals {
				switch hevcNalType(nal) {
				case hevcNalVPS, hevcNalSPS, hevcNalPPS:
					params = append(params, nal)
				default:
					slices = append(slices, nal)
				}
			}
			pts := uint64(time.Since(s.started).Microseconds()) + 1
			// Parameter sets carried in-band replace the config when they differ.
			if len(params) >= 3 {
				if cfg := annexB(params...); !bytes.Equal(cfg, s.config) {
					s.config = cfg
					s.pending = append(s.pending, packet{0, 1, cfg})
				}
			}
			if len(slices) > 0 {
				var flags uint32
				if hdr[4] != 1 {
					flags = 2
				}
				s.pending = append(s.pending, packet{pts, flags, annexB(slices...)})
			}
		case 3:
			var c struct {
				Description string `json:"description"`
			}
			if json.Unmarshal(body, &c) == nil && c.Description != "" {
				old := s.config
				if err := s.setConfig(c.Description); err == nil && !bytes.Equal(old, s.config) {
					s.pending = append(s.pending, packet{0, 1, s.config})
				}
			}
		default:
			// 4 rotation, 5 online/offline notices: nothing to forward
		}
	}
}

func (s *coreDeviceSession) get(path string) (*http.Response, error) {
	req, err := http.NewRequest("GET", s.base+path, nil)
	if err != nil {
		return nil, err
	}
	if s.password != "" {
		req.SetBasicAuth("icast", s.password)
	}
	return s.client.Do(req)
}

func (s *coreDeviceSession) post(path string, body any) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequest("POST", s.base+path, bytes.NewReader(b))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if s.password != "" {
		req.SetBasicAuth("icast", s.password)
	}
	resp, err := s.client.Do(req)
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
}

// inputLoop sends input in order on one connection. Touch moves are dropped when newer
// input is already queued, so a slow link never builds up a backlog of stale positions.
func (s *coreDeviceSession) inputLoop() {
	for {
		select {
		case <-s.closed:
			return
		case r := <-s.inputQ:
			if r.move && len(s.inputQ) > 0 {
				continue
			}
			s.post(r.path, r.body)
		}
	}
}

func (s *coreDeviceSession) enqueue(r inputReq) {
	select {
	case s.inputQ <- r:
	default: // queue full: drop rather than block the control stream
	}
}

// Touch: the server's interface carries one touch point, so the first finger to go down
// owns it until it lifts (two-finger pinch is not available on this backend).
func (s *coreDeviceSession) Touch(action, finger int, x, y float64) {
	s.mu.Lock()
	if action == 0 && s.active == -1 {
		s.active = finger
	}
	mine := s.active == finger
	if mine && action == 1 {
		s.active = -1
	}
	s.mu.Unlock()
	if !mine {
		return
	}
	clamp := func(v float64) int {
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		return int(v*65535 + 0.5)
	}
	kind := "contact"
	if action == 1 {
		kind = "release"
	}
	s.enqueue(inputReq{"/touch", map[string]any{"type": kind, "x": clamp(x), "y": clamp(y)}, action == 2})
}

var consumerButtons = map[uint16]string{0x40: "home", 0x30: "lock", 0xE9: "volume-up", 0xEA: "volume-down", 0xE2: "mute"}

func (s *coreDeviceSession) Key(page, usage uint16, down bool) {
	if page == pageConsumer {
		if name, ok := consumerButtons[usage]; ok {
			state := "up"
			if down {
				state = "down"
			}
			s.enqueue(inputReq{"/button", map[string]any{"name": name, "state": state}, false})
		}
		return
	}
	if page != pageKeyboard {
		return
	}
	// The server wants the full set of keys currently held.
	s.mu.Lock()
	if down {
		s.keys[usage] = true
	} else {
		delete(s.keys, usage)
	}
	held := make([]int, 0, len(s.keys))
	for k := range s.keys {
		held = append(held, int(k))
	}
	s.mu.Unlock()
	sort.Ints(held)
	s.enqueue(inputReq{"/key", map[string]any{"usages": held}, false})
}

func (s *coreDeviceSession) SetClipboard(text string) {
	s.enqueue(inputReq{"/clipboard", map[string]any{"text": text}, false})
}

func (s *coreDeviceSession) RequestClipboard() {
	go func() {
		resp, err := s.get("/clipboard")
		if err != nil {
			return
		}
		defer resp.Body.Close()
		var c struct {
			Text *string `json:"text"`
		}
		if json.NewDecoder(resp.Body).Decode(&c) == nil && c.Text != nil {
			select {
			case s.clip <- *c.Text:
			default:
			}
		}
	}()
}

func (s *coreDeviceSession) RequestKeyframe() {
	go func() {
		if resp, err := s.get("/pli"); err == nil {
			resp.Body.Close()
		}
	}()
}

func (s *coreDeviceSession) readClipboard() (string, error) {
	select {
	case t := <-s.clip:
		return t, nil
	case <-s.closed:
		return "", io.EOF
	}
}

func (s *coreDeviceSession) Close() {
	s.once.Do(func() {
		// lift anything still held before going away
		s.post("/key", map[string]any{"usages": []int{}})
		close(s.closed)
		if s.stream != nil {
			s.stream.Close()
		}
		if s.proc != nil && s.proc.Process != nil {
			s.proc.Process.Kill()
			s.proc.Wait()
		}
	})
}
