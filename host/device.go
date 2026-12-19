package main

// Device session: pushes the embedded server to the phone over SSH (itself carried over
// usbmux, so only the USB cable is involved), starts it, and opens the video and control
// pipes.

import (
	"bufio"
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

//go:embed assets/icastd
var serverBinary []byte

type serverOpts struct {
	MaxSize   int
	Fps       int
	Bitrate   int
	Clipboard bool
	NoWake    bool
}

type deviceSession struct {
	Width, Height int
	Video         net.Conn
	Control       net.Conn

	name   string
	ctlMu  sync.Mutex
	client *ssh.Client
	run    *ssh.Session
	stdin  io.WriteCloser
	remote string
	once   sync.Once
}

func sshUser() string {
	if u := env("SSH_USER"); u != "" {
		return u
	}
	return "root"
}

func sshAuth() []ssh.AuthMethod {
	var methods []ssh.AuthMethod
	var signers []ssh.Signer
	home, _ := os.UserHomeDir()
	keys := []string{env("SSH_KEY")}
	for _, n := range []string{"id_ed25519", "id_rsa", "id_ecdsa"} {
		keys = append(keys, filepath.Join(home, ".ssh", n))
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		if b, err := os.ReadFile(k); err == nil {
			if s, err := ssh.ParsePrivateKey(b); err == nil {
				signers = append(signers, s)
			}
		}
	}
	if len(signers) > 0 {
		methods = append(methods, ssh.PublicKeys(signers...))
	}
	pw := env("SSH_PASSWORD")
	if pw == "" {
		pw = "alpine" // stock jailbreak default; override with ICAST_SSH_PASSWORD
	}
	methods = append(methods, ssh.Password(pw))
	methods = append(methods, ssh.KeyboardInteractive(func(_, _ string, qs []string, _ []bool) ([]string, error) {
		ans := make([]string, len(qs))
		for i := range qs {
			ans[i] = pw
		}
		return ans, nil
	}))
	return methods
}

// sshConnect reaches the phone's SSH server through usbmux. Port 22 is OpenSSH on
// palera1n rootful; 44 is the dropbear some jailbreaks ship; 2222 is common on rootless.
func sshConnect(dev muxDevice) (*ssh.Client, error) {
	ports := []int{22, 44, 2222}
	if p := env("SSH_PORT"); p != "" {
		var n int
		fmt.Sscanf(p, "%d", &n)
		ports = []int{n}
	}
	var lastErr error
	for _, port := range ports {
		raw, err := muxConnect(dev.ID, port)
		if err != nil {
			lastErr = err
			continue
		}
		cfg := &ssh.ClientConfig{
			User: sshUser(),
			Auth: sshAuth(),
			// Trust on first use: the device's host key is recorded the first time and must
			// match afterwards, so a fake device service cannot collect the SSH password.
			HostKeyCallback: pinnedHostKey(dev.Serial),
			Timeout:         8 * time.Second,
		}
		raw.SetDeadline(time.Now().Add(10 * time.Second))
		cc, chans, reqs, err := ssh.NewClientConn(raw, fmt.Sprintf("usbmux:%d", port), cfg)
		if err != nil {
			raw.Close()
			if errors.Is(err, errHostKeyChanged) {
				return nil, err
			}
			lastErr = fmt.Errorf("ssh on device port %d: %w", port, err)
			continue
		}
		raw.SetDeadline(time.Time{})
		return ssh.NewClient(cc, chans, reqs), nil
	}
	return nil, fmt.Errorf("could not open SSH to the phone: %w (set ICAST_SSH_USER / ICAST_SSH_PASSWORD / ICAST_SSH_PORT)", lastErr)
}

func sshOutput(c *ssh.Client, cmd string, stdin io.Reader) (string, string, error) {
	s, err := c.NewSession()
	if err != nil {
		return "", "", err
	}
	defer s.Close()
	var out, errb strings.Builder
	s.Stdout, s.Stderr, s.Stdin = &out, &errb, stdin
	err = s.Run(cmd)
	return out.String(), errb.String(), err
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

var reRemoteDir = regexp.MustCompile(`^/var/tmp/\.icast\.[A-Za-z0-9]{8,}$`)

// pushServer uploads the server binary into a fresh private folder (mode 0700, made by
// mktemp) and returns the binary's path. Writing into a folder only root can enter means
// no other process on the device can swap the file or redirect the write with a symlink.
func pushServer(c *ssh.Client) (string, error) {
	out, stderr, err := sshOutput(c,
		`umask 077 && d="$(mktemp -d /var/tmp/.icast.XXXXXXXX)" && cat > "$d/icastd" && chmod 700 "$d/icastd" && echo "$d"`,
		strings.NewReader(string(serverBinary)))
	if err != nil {
		return "", fmt.Errorf("upload failed: %v %s", err, stderr)
	}
	dir := strings.TrimSpace(out)
	if !reRemoteDir.MatchString(dir) {
		return "", fmt.Errorf("upload failed: unexpected temp folder %q", dir)
	}
	return dir + "/icastd", nil
}

// removeRemote deletes the private upload folder of a pushed server.
func removeRemote(c *ssh.Client, remote string) {
	if dir := strings.TrimSuffix(remote, "/icastd"); reRemoteDir.MatchString(dir) {
		sshOutput(c, "rm -rf "+dir, nil)
	}
}

// errHostKeyChanged stops the connection attempt outright: trying another port would let
// whatever answers there be trusted instead.
var errHostKeyChanged = errors.New("host key changed")

// pinnedHostKey records a device's SSH host key the first time iCast connects to it
// (per UDID, in <icast home>/known_hosts) and refuses any other key afterwards.
func pinnedHostKey(udid string) ssh.HostKeyCallback {
	return func(_ string, _ net.Addr, key ssh.PublicKey) error {
		path := filepath.Join(icastHome(), "known_hosts")
		got := key.Type() + " " + base64.StdEncoding.EncodeToString(key.Marshal())
		known := false
		if b, err := os.ReadFile(path); err == nil {
			for _, line := range strings.Split(string(b), "\n") {
				if name, rec, ok := strings.Cut(strings.TrimSpace(line), " "); ok && name == udid {
					if rec == got {
						return nil
					}
					known = true
				}
			}
		}
		if known {
			return fmt.Errorf("%w: the SSH host key of device %s is not the one recorded in %s. If you "+
				"reinstalled its jailbreak or SSH server, delete the lines starting with %s there and try again; "+
				"otherwise something is impersonating the device", errHostKeyChanged, udid, path, udid)
		}
		os.MkdirAll(filepath.Dir(path), 0o700)
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("cannot record the device's SSH host key: %w", err)
		}
		defer f.Close()
		_, err = fmt.Fprintf(f, "%s %s\n", udid, got)
		return err
	}
}

// runProbe executes one of the server's diagnostic probes and returns stdout/stderr.
func runProbe(dev muxDevice, args string) (stdout, stderr string, err error) {
	c, err := sshConnect(dev)
	if err != nil {
		return "", "", err
	}
	defer c.Close()
	remote, err := pushServer(c)
	if err != nil {
		return "", "", err
	}
	defer removeRemote(c, remote)
	return sshOutput(c, "DISABLE_TWEAKS=1 "+remote+" --cleanup "+args, nil)
}

func startDevice(dev muxDevice, o serverOpts, logw io.Writer) (*deviceSession, error) {
	c, err := sshConnect(dev)
	if err != nil {
		return nil, err
	}
	ds := &deviceSession{client: c}
	fail := func(e error) (*deviceSession, error) { ds.Close(); return nil, e }

	ds.name = "iPhone"
	if out, _, e := sshOutput(c, "uname -m", nil); e == nil && strings.TrimSpace(out) != "" {
		ds.name = cleanText(out)
	}
	if ds.remote, err = pushServer(c); err != nil {
		return fail(err)
	}
	token := randHex(16)
	pb := make([]byte, 2)
	rand.Read(pb)
	port := 27200 + int(binary.BigEndian.Uint16(pb))%2000 // random, so a stale server cannot collide
	cmd := fmt.Sprintf("DISABLE_TWEAKS=1 %s --cleanup --token-stdin --port %d --max-size %d --fps %d --bitrate %d",
		ds.remote, port, o.MaxSize, o.Fps, o.Bitrate)
	if o.Clipboard {
		cmd += " --clipboard"
	}
	if o.NoWake {
		cmd += " --no-wake"
	}
	if ds.run, err = c.NewSession(); err != nil {
		return fail(err)
	}
	// The server exits when its stdin closes, so it can never outlive this process.
	if ds.stdin, err = ds.run.StdinPipe(); err != nil {
		return fail(err)
	}
	stdout, err := ds.run.StdoutPipe()
	if err != nil {
		return fail(err)
	}
	ds.run.Stderr = logw
	if err = ds.run.Start(cmd); err != nil {
		return fail(err)
	}
	// The token travels on stdin, not on the command line, so other processes on the
	// device cannot read it from the process list.
	if _, err = io.WriteString(ds.stdin, token+"\n"); err != nil {
		return fail(err)
	}

	ready := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "READY") {
				ready <- line
			} else {
				fmt.Fprintln(logw, line)
			}
		}
		close(ready)
	}()
	select {
	case line, ok := <-ready:
		if !ok {
			return fail(fmt.Errorf("server exited before becoming ready"))
		}
		fmt.Fprintln(logw, "[icast] server:", line)
	case <-time.After(10 * time.Second):
		return fail(fmt.Errorf("server did not become ready in 10s"))
	}

	tok, _ := hex.DecodeString(token)
	open := func(kind byte) (net.Conn, error) {
		conn, err := muxConnect(dev.ID, port)
		if err != nil {
			return nil, err
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			tc.SetNoDelay(true)
		}
		if _, err := conn.Write(append([]byte{kind}, tok...)); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}
	if ds.Video, err = open('V'); err != nil {
		return fail(err)
	}
	hdr := make([]byte, 12)
	ds.Video.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err = io.ReadFull(ds.Video, hdr); err != nil || string(hdr[:4]) != "ISCP" {
		return fail(fmt.Errorf("bad video header from server: %v", err))
	}
	ds.Video.SetReadDeadline(time.Time{})
	ds.Width = int(binary.BigEndian.Uint32(hdr[4:]))
	ds.Height = int(binary.BigEndian.Uint32(hdr[8:]))
	if ds.Control, err = open('C'); err != nil {
		return fail(err)
	}
	return ds, nil
}

// readPacket reads one video packet: pts (µs), flags (1 config, 2 key) and payload.
func (ds *deviceSession) readPacket() (pts uint64, flags uint32, payload []byte, err error) {
	hdr := make([]byte, 16)
	if _, err = io.ReadFull(ds.Video, hdr); err != nil {
		return
	}
	pts = binary.BigEndian.Uint64(hdr[0:])
	flags = binary.BigEndian.Uint32(hdr[8:])
	n := binary.BigEndian.Uint32(hdr[12:])
	if n > 16<<20 {
		err = fmt.Errorf("oversized video packet (%d bytes)", n)
		return
	}
	payload = make([]byte, n)
	_, err = io.ReadFull(ds.Video, payload)
	return
}

func (ds *deviceSession) sendControl(b []byte) error {
	ds.ctlMu.Lock()
	defer ds.ctlMu.Unlock()
	if ds.Control == nil {
		return io.ErrClosedPipe
	}
	_, err := ds.Control.Write(b)
	return err
}

func (ds *deviceSession) Touch(action, finger int, x, y float64) {
	cl := func(v float64) uint16 {
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		return uint16(v*65535 + 0.5)
	}
	b := []byte{1, byte(action), byte(finger), 0, 0, 0, 0}
	binary.BigEndian.PutUint16(b[3:], cl(x))
	binary.BigEndian.PutUint16(b[5:], cl(y))
	ds.sendControl(b)
}

func (ds *deviceSession) Key(page, usage uint16, down bool) {
	b := []byte{2, 0, 0, 0, 0, 0}
	binary.BigEndian.PutUint16(b[1:], page)
	binary.BigEndian.PutUint16(b[3:], usage)
	if down {
		b[5] = 1
	}
	ds.sendControl(b)
}

func (ds *deviceSession) SetClipboard(text string) {
	b := make([]byte, 5, 5+len(text))
	b[0] = 3
	binary.BigEndian.PutUint32(b[1:], uint32(len(text)))
	ds.sendControl(append(b, text...))
}

func (ds *deviceSession) RequestClipboard() { ds.sendControl([]byte{4}) }
func (ds *deviceSession) RequestKeyframe()  { ds.sendControl([]byte{5}) }
func (ds *deviceSession) ReleaseAll()       { ds.sendControl([]byte{6}) }

// Close ends the session. Closing the control pipe and the server's stdin both make the
// server lift any held touches and exit; the temp binary is removed as a last resort in
// case the server never got far enough to unlink itself.
func (ds *deviceSession) Close() {
	ds.once.Do(func() {
		if ds.Control != nil {
			ds.ReleaseAll()
			time.Sleep(50 * time.Millisecond)
			ds.Control.Close()
		}
		if ds.Video != nil {
			ds.Video.Close()
		}
		if ds.stdin != nil {
			ds.stdin.Close()
		}
		if ds.run != nil {
			done := make(chan struct{})
			go func() { ds.run.Wait(); close(done) }()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				ds.run.Signal(ssh.SIGTERM)
			}
			ds.run.Close()
		}
		if ds.client != nil {
			if ds.remote != "" {
				removeRemote(ds.client, ds.remote)
			}
			ds.client.Close()
		}
	})
}
