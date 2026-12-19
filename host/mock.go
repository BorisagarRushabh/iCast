package main

// A stand-in for the iPhone, used to test the viewer-facing half without a device. It
// produces a live H.264 test pattern with ffmpeg and records the input it is given.

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

type mockSession struct {
	w, h   int
	cmd    *exec.Cmd
	pkts   chan mockPkt
	clip   chan string
	log    *os.File
	mu     sync.Mutex
	closed chan struct{}
	once   sync.Once
}

type mockPkt struct {
	pts     uint64
	flags   uint32
	payload []byte
}

func startMock(o serverOpts) (session, error) {
	m := &mockSession{w: 562, h: 1218, pkts: make(chan mockPkt, 8), clip: make(chan string, 4), closed: make(chan struct{})}
	if p := env("MOCK_LOG"); p != "" {
		m.log, _ = os.Create(p)
	}
	fps := o.Fps
	if fps <= 0 || fps > 60 {
		fps = 30
	}
	m.cmd = exec.Command("ffmpeg", "-loglevel", "error", "-re", "-f", "lavfi", "-i",
		fmt.Sprintf("testsrc2=size=%dx%d:rate=%d", m.w, m.h, fps),
		"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-pix_fmt", "yuv420p",
		"-x264-params", "aud=1:keyint=60:repeat-headers=1", "-bsf:v", "h264_mp4toannexb", "-f", "h264", "-")
	out, err := m.cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := m.cmd.Start(); err != nil {
		return nil, fmt.Errorf("mock needs ffmpeg: %w", err)
	}
	go m.pump(out, fps)
	return m, nil
}

// pump splits the Annex-B stream into access units on AUD NALs and separates SPS/PPS
// into config packets, matching what the real server sends.
func (m *mockSession) pump(r io.Reader, fps int) {
	defer close(m.pkts)
	br := bufio.NewReaderSize(r, 1<<20)
	var au []byte
	var frame uint64
	var lastCfg []byte
	flush := func() {
		if len(au) == 0 {
			return
		}
		var cfg, body []byte
		key := false
		for _, nal := range splitNALs(au) {
			t := nal[len(nal)-len(bytes.TrimLeft(nal, "\x00")):][1] & 0x1F
			switch t {
			case 7, 8:
				cfg = append(cfg, nal...)
			case 9: // AUD: framing only
			default:
				if t == 5 {
					key = true
				}
				body = append(body, nal...)
			}
		}
		if len(cfg) > 0 && !bytes.Equal(cfg, lastCfg) {
			lastCfg = cfg
			m.send(mockPkt{0, 1, cfg})
		}
		if len(body) > 0 {
			var fl uint32
			if key {
				fl = 2
			}
			m.send(mockPkt{frame * 1000000 / uint64(fps), fl, body})
			frame++
		}
		au = au[:0]
	}
	buf := make([]byte, 0, 1<<20)
	tmp := make([]byte, 64<<10)
	for {
		n, err := br.Read(tmp)
		buf = append(buf, tmp[:n]...)
		for {
			// An access unit ends where the next AUD (00 00 00 01 09) begins.
			i := bytes.Index(buf[4:], []byte{0, 0, 0, 1, 9})
			if len(buf) < 5 || i < 0 {
				break
			}
			au = append(au[:0], buf[:i+4]...)
			buf = buf[i+4:]
			flush()
		}
		if err != nil {
			return
		}
	}
}

func splitNALs(b []byte) [][]byte {
	var out [][]byte
	start := -1
	for i := 0; i+3 < len(b); i++ {
		if b[i] == 0 && b[i+1] == 0 && (b[i+2] == 1 || (b[i+2] == 0 && b[i+3] == 1)) {
			if start >= 0 {
				out = append(out, b[start:i])
			}
			start = i
			if b[i+2] == 1 {
				i += 2
			} else {
				i += 3
			}
		}
	}
	if start >= 0 {
		out = append(out, b[start:])
	}
	return out
}

func (m *mockSession) send(p mockPkt) {
	select {
	case m.pkts <- p:
	case <-m.closed:
	}
}

func (m *mockSession) record(format string, a ...any) {
	if m.log == nil {
		return
	}
	m.mu.Lock()
	fmt.Fprintf(m.log, format+"\n", a...)
	m.mu.Unlock()
}

func (m *mockSession) Name() string     { return "iPhone (mock)" }
func (m *mockSession) Codec() string    { return "h264" }
func (m *mockSession) Size() (int, int) { return m.w, m.h }
func (m *mockSession) readPacket() (uint64, uint32, []byte, error) {
	p, ok := <-m.pkts
	if !ok {
		return 0, 0, nil, io.EOF
	}
	return p.pts, p.flags, p.payload, nil
}
func (m *mockSession) readClipboard() (string, error) {
	select {
	case s := <-m.clip:
		return s, nil
	case <-m.closed:
		return "", io.EOF
	}
}
func (m *mockSession) Touch(action, finger int, x, y float64) {
	m.record("touch action=%d finger=%d x=%.4f y=%.4f", action, finger, x, y)
}
func (m *mockSession) Key(page, usage uint16, down bool) {
	m.record("key page=0x%02x usage=0x%02x down=%v", page, usage, down)
}
func (m *mockSession) SetClipboard(text string) { m.record("setclip %q", text) }
func (m *mockSession) RequestClipboard()        { m.record("getclip"); m.clip <- "mock-clipboard" }
func (m *mockSession) RequestKeyframe()         { m.record("keyframe") }
func (m *mockSession) Close() {
	m.once.Do(func() {
		close(m.closed)
		if m.cmd != nil && m.cmd.Process != nil {
			m.cmd.Process.Kill()
		}
		time.Sleep(20 * time.Millisecond)
		if m.log != nil {
			m.log.Close()
		}
	})
}
