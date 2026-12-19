package main

// A simulated version of the iOS 27 viewer server's HTTP interface, used to test the
// coredevice backend without an iOS 27 device. It serves a live HEVC test pattern in the
// same framing and records the input it receives.
//
//	icast-cli mock-coredevice PORT [LOGFILE]
//	ICAST_BACKEND=coredevice ICAST_COREDEVICE_URL=http://127.0.0.1:PORT icast-cli

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"sync"
)

type mockCD struct {
	mu      sync.Mutex
	params  [][]byte // VPS, SPS, PPS
	subs    map[chan []byte]bool
	lastKey []byte
	log     io.Writer
	clip    string
}

func (m *mockCD) record(format string, a ...any) {
	m.mu.Lock()
	fmt.Fprintf(m.log, format+"\n", a...)
	m.mu.Unlock()
}

// hvcc builds a minimal hvcC record holding the parameter sets.
func (m *mockCD) hvcc() []byte {
	b := make([]byte, 22)
	b[0] = 1
	b = append(b, byte(len(m.params)))
	for _, p := range m.params {
		b = append(b, byte(hevcNalType(p)), 0, 1)
		b = binary.BigEndian.AppendUint16(b, uint16(len(p)))
		b = append(b, p...)
	}
	return b
}

func frame(typ byte, body []byte) []byte {
	out := binary.BigEndian.AppendUint32(nil, uint32(len(body)+1))
	return append(append(out, typ), body...)
}

func (m *mockCD) pump(r io.Reader) {
	br := bufio.NewReaderSize(r, 1<<20)
	buf := make([]byte, 0, 1<<20)
	tmp := make([]byte, 64<<10)
	aud := []byte{0, 0, 0, 1, 0x46} // HEVC access unit delimiter (NAL type 35)
	emit := func(au []byte) {
		var body []byte
		key := false
		var params [][]byte
		for _, raw := range splitNALs(au) {
			nal := bytes.TrimLeft(raw, "\x00")[1:] // drop the start code
			switch t := hevcNalType(nal); {
			case t == 35:
				continue
			case t == hevcNalVPS || t == hevcNalSPS || t == hevcNalPPS:
				params = append(params, nal)
			default:
				if t >= 16 && t <= 21 {
					key = true
				}
			}
			body = binary.BigEndian.AppendUint32(body, uint32(len(nal)))
			body = append(body, nal...)
		}
		if len(body) == 0 {
			return
		}
		m.mu.Lock()
		if len(params) >= 3 {
			m.params = params
		}
		typ := byte(1)
		if key {
			typ = 0
		}
		msg := frame(typ, body)
		if key {
			m.lastKey = msg
		}
		for ch, waiting := range m.subs {
			if waiting && !key {
				continue // like the real server, a new viewer starts on a key frame
			}
			m.subs[ch] = false
			select {
			case ch <- msg:
			default:
			}
		}
		m.mu.Unlock()
	}
	for {
		n, err := br.Read(tmp)
		buf = append(buf, tmp[:n]...)
		for len(buf) > 5 {
			i := bytes.Index(buf[5:], aud)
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

func cmdMockCoreDevice(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: icast-cli mock-coredevice PORT [LOGFILE]")
		return 64
	}
	m := &mockCD{subs: map[chan []byte]bool{}, log: io.Discard}
	if len(args) > 1 {
		f, err := os.Create(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer f.Close()
		m.log = f
	}
	ff := exec.Command("ffmpeg", "-loglevel", "error", "-re", "-f", "lavfi", "-i", "testsrc2=size=590x1278:rate=30",
		"-c:v", "libx265", "-preset", "ultrafast", "-tune", "zerolatency", "-pix_fmt", "yuv420p",
		"-x265-params", "aud=1:keyint=30:repeat-headers=1:bframes=0:log-level=error", "-f", "hevc", "-")
	out, err := ff.StdoutPipe()
	if err != nil || ff.Start() != nil {
		fmt.Fprintln(os.Stderr, "the mock needs ffmpeg with libx265")
		return 1
	}
	defer ff.Process.Kill()
	go m.pump(out)

	body := func(r *http.Request) map[string]any {
		var v map[string]any
		json.NewDecoder(r.Body).Decode(&v)
		return v
	}
	http.HandleFunc("/codec", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		ready := len(m.params) >= 3
		desc := ""
		if ready {
			desc = base64.StdEncoding.EncodeToString(m.hvcc())
		}
		m.mu.Unlock()
		if !ready {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"codec": "hev1.1.6.L93.B0", "description": desc})
	})
	http.HandleFunc("/stream.bin", func(w http.ResponseWriter, r *http.Request) {
		ch := make(chan []byte, 64)
		m.mu.Lock()
		m.subs[ch] = true
		m.mu.Unlock()
		defer func() { m.mu.Lock(); delete(m.subs, ch); m.mu.Unlock() }()
		fl, _ := w.(http.Flusher)
		for {
			select {
			case msg := <-ch:
				if _, err := w.Write(msg); err != nil {
					return
				}
				if fl != nil {
					fl.Flush()
				}
			case <-r.Context().Done():
				return
			}
		}
	})
	http.HandleFunc("/touch", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		m.record("touch %v x=%v y=%v", b["type"], b["x"], b["y"])
		w.Write([]byte("ok"))
	})
	http.HandleFunc("/key", func(w http.ResponseWriter, r *http.Request) {
		m.record("key usages=%v", body(r)["usages"])
		w.Write([]byte("ok"))
	})
	http.HandleFunc("/button", func(w http.ResponseWriter, r *http.Request) {
		b := body(r)
		m.record("button %v %v", b["name"], b["state"])
		w.Write([]byte("ok"))
	})
	http.HandleFunc("/clipboard", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			m.clip, _ = body(r)["text"].(string)
			m.record("clipboard set %q", m.clip)
			w.Write([]byte(`{"ok":true}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"text": m.clip, "image": nil})
	})
	http.HandleFunc("/pli", func(w http.ResponseWriter, r *http.Request) { m.record("keyframe request") })
	fmt.Fprintln(os.Stderr, "mock coredevice server on 127.0.0.1:"+args[0])
	if err := http.ListenAndServe("127.0.0.1:"+args[0], nil); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}
