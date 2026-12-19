package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeInput records what the translator asks the device to do.
type fakeInput struct {
	mu  sync.Mutex
	log []string
}

func (f *fakeInput) add(s string) { f.mu.Lock(); f.log = append(f.log, s); f.mu.Unlock() }
func (f *fakeInput) Touch(a, finger int, x, y float64) {
	f.add(fmt.Sprintf("touch %d f%d %.3f %.3f", a, finger, x, y))
}
func (f *fakeInput) Key(page, usage uint16, down bool) {
	f.add(fmt.Sprintf("key %02x/%02x %v", page, usage, down))
}
func (f *fakeInput) SetClipboard(t string) { f.add("setclip " + t) }
func (f *fakeInput) RequestClipboard()     { f.add("getclip") }
func (f *fakeInput) RequestKeyframe()      { f.add("keyframe") }
func (f *fakeInput) joined() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.log, "; ")
}

// Builders for the viewer's control messages (protocol version 4.1).
func touchMsg(action byte, pointer uint64, x, y int32, w, h uint16) []byte {
	b := make([]byte, 32)
	b[0], b[1] = msgInjectTouch, action
	binary.BigEndian.PutUint64(b[2:], pointer)
	binary.BigEndian.PutUint32(b[10:], uint32(x))
	binary.BigEndian.PutUint32(b[14:], uint32(y))
	binary.BigEndian.PutUint16(b[18:], w)
	binary.BigEndian.PutUint16(b[20:], h)
	return b
}

func keyMsg(action byte, code uint32) []byte {
	b := make([]byte, 14)
	b[0], b[1] = msgInjectKeycode, action
	binary.BigEndian.PutUint32(b[2:], code)
	return b
}

func textMsg(s string) []byte {
	b := make([]byte, 5)
	b[0] = msgInjectText
	binary.BigEndian.PutUint32(b[1:], uint32(len(s)))
	return append(b, s...)
}

func run(t *testing.T, msgs ...[]byte) (*fakeInput, *bytes.Buffer) {
	t.Helper()
	in := &fakeInput{}
	var back bytes.Buffer
	tr := newTranslator(in, &back, io.Discard)
	if err := tr.run(bytes.NewReader(bytes.Join(msgs, nil))); err != io.EOF {
		t.Fatalf("run: %v", err)
	}
	time.Sleep(400 * time.Millisecond) // let gesture goroutines finish
	return in, &back
}

func TestMouseClickBecomesTouch(t *testing.T) {
	mouse := ^uint64(0)
	in, _ := run(t, touchMsg(0, mouse, 281, 609, 562, 1218), touchMsg(2, mouse, 300, 609, 562, 1218),
		touchMsg(1, mouse, 300, 609, 562, 1218))
	want := "touch 0 f0 0.500 0.500; touch 2 f0 0.534 0.500; touch 1 f0 0.534 0.500"
	if got := in.joined(); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestHoverIsIgnoredAndPinchUsesSecondFinger(t *testing.T) {
	in, _ := run(t, touchMsg(7, ^uint64(0), 10, 10, 100, 100), touchMsg(0, ^uint64(0)-2, 50, 50, 100, 100))
	if got := in.joined(); got != "touch 0 f1 0.500 0.500" {
		t.Fatalf("got %s", got)
	}
}

func TestLetterKeycodeAndCtrlMapsToCmd(t *testing.T) {
	in, _ := run(t, keyMsg(0, 113), keyMsg(0, 31), keyMsg(1, 31), keyMsg(1, 113)) // Ctrl+C
	want := "key 07/e3 true; key 07/06 true; key 07/06 false; key 07/e3 false"
	if got := in.joined(); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestTextUsesShiftForUppercaseAndSymbols(t *testing.T) {
	in, _ := run(t, textMsg("a!"))
	want := "key 07/04 true; key 07/04 false; key 07/e1 true; key 07/1e true; key 07/1e false; key 07/e1 false"
	if got := in.joined(); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestHomeBackAndVolume(t *testing.T) {
	in, _ := run(t, keyMsg(0, 3), keyMsg(0, 24), []byte{msgBackOrScreenOn, 0})
	got := in.joined()
	for _, w := range []string{"key 0c/40 true", "key 0c/40 false", "key 0c/e9 true", "key 07/2f true"} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q in %s", w, got)
		}
	}
}

func TestSetClipboardAcksAndPastes(t *testing.T) {
	msg := make([]byte, 14)
	msg[0] = msgSetClipboard
	binary.BigEndian.PutUint64(msg[1:], 7) // sequence
	msg[9] = 1                             // paste
	binary.BigEndian.PutUint32(msg[10:], 2)
	in, back := run(t, append(msg, "hi"...))
	if got := in.joined(); !strings.HasPrefix(got, "setclip hi") || !strings.Contains(got, "key 07/19 true") {
		t.Fatalf("got %s", got)
	}
	ack := back.Bytes()
	if len(ack) != 9 || ack[0] != 1 || binary.BigEndian.Uint64(ack[1:]) != 7 {
		t.Fatalf("bad ack % x", ack)
	}
}

// Every message type must be consumed exactly, or the stream desynchronises.
func TestAllMessageLengthsStayInSync(t *testing.T) {
	uhid := []byte{msgUhidCreate, 0, 1, 0, 2, 0, 3, 2, 'k', 'b', 0, 3, 9, 9, 9}
	scroll := make([]byte, 21)
	scroll[0] = msgInjectScroll
	binary.BigEndian.PutUint16(scroll[9:], 100)
	binary.BigEndian.PutUint16(scroll[11:], 100)
	msgs := [][]byte{
		{msgExpandNotificationPanel}, {msgExpandSettingsPanel}, {msgCollapsePanels}, {msgGetClipboard, 0},
		{msgSetDisplayPower, 1}, {msgRotateDevice}, uhid, {msgUhidInput, 0, 1, 0, 2, 5, 6}, {msgUhidDestroy, 0, 1},
		{msgOpenHardKeyboardSettings}, {msgStartApp, 3, 'a', 'b', 'c'}, {msgResetVideo}, {msgCameraSetTorch, 1},
		{msgCameraZoomIn}, {msgCameraZoomOut}, {msgResizeDisplay, 0, 1, 0, 2}, {msgScanFile, 0, 0, 0, 1, 'x'}, scroll,
		keyMsg(0, 29), // sentinel: only parsed correctly if everything before it was consumed exactly
	}
	in, _ := run(t, msgs...)
	if got := in.joined(); !strings.Contains(got, "key 07/04 true") {
		t.Fatalf("stream desynchronised: %s", got)
	}
}
