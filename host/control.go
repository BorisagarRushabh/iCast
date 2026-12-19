package main

// Translates the viewer's control protocol (Android-flavoured: keycodes, MotionEvents, panel
// commands) into iPhone input: touches in panel space and HID key usages.

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"sync"
	"time"
)

// Viewer control message types (protocol version 4.1).
const (
	msgInjectKeycode = iota
	msgInjectText
	msgInjectTouch
	msgInjectScroll
	msgBackOrScreenOn
	msgExpandNotificationPanel
	msgExpandSettingsPanel
	msgCollapsePanels
	msgGetClipboard
	msgSetClipboard
	msgSetDisplayPower
	msgRotateDevice
	msgUhidCreate
	msgUhidInput
	msgUhidDestroy
	msgOpenHardKeyboardSettings
	msgStartApp
	msgResetVideo
	msgCameraSetTorch
	msgCameraZoomIn
	msgCameraZoomOut
	msgResizeDisplay
	msgScanFile
)

const (
	pageKeyboard = 0x07
	pageConsumer = 0x0C

	usageHome    = 0x40 // Consumer "Menu": the Home button
	usagePower   = 0x30
	usageVolUp   = 0xE9
	usageVolDown = 0xEA
	usageShift   = 0xE1
	usageCmd     = 0xE3
)

// input is what the translator drives; deviceSession implements it.
type input interface {
	Touch(action, finger int, x, y float64)
	Key(page, usage uint16, down bool)
	SetClipboard(text string)
	RequestClipboard()
	RequestKeyframe()
}

// Android keycode -> HID keyboard usage.
var keycodeToHID = map[uint32]uint16{
	7: 0x27, 8: 0x1E, 9: 0x1F, 10: 0x20, 11: 0x21, 12: 0x22, 13: 0x23, 14: 0x24, 15: 0x25, 16: 0x26, // 0-9
	19: 0x52, 20: 0x51, 21: 0x50, 22: 0x4F, // dpad up/down/left/right
	55: 0x36, 56: 0x37, 61: 0x2B, 62: 0x2C, 66: 0x28, 67: 0x2A, 68: 0x35, 69: 0x2D, 70: 0x2E,
	71: 0x2F, 72: 0x30, 73: 0x31, 74: 0x33, 75: 0x34, 76: 0x38,
	92: 0x4B, 93: 0x4E, 111: 0x29, 112: 0x4C, 115: 0x39, 122: 0x4A, 123: 0x4D, 124: 0x49,
	131: 0x3A, 132: 0x3B, 133: 0x3C, 134: 0x3D, 135: 0x3E, 136: 0x3F, 137: 0x40, 138: 0x41, 139: 0x42, 140: 0x43, 141: 0x44, 142: 0x45,
	59: 0xE1, 60: 0xE5, // shift
	57: 0xE2, 58: 0xE6, // alt -> option
	// Ctrl on the PC acts as Cmd on the iPhone, so Ctrl+C / Ctrl+V / Ctrl+A behave as expected.
	113: 0xE3, 114: 0xE7,
	117: 0xE3, 118: 0xE7, // meta -> cmd
}

func init() {
	for k := uint32(29); k <= 54; k++ { // KEYCODE_A..KEYCODE_Z
		keycodeToHID[k] = uint16(0x04 + (k - 29))
	}
}

// asciiToHID maps a printable ASCII character to (usage, needsShift) on a US layout.
func asciiToHID(r rune) (uint16, bool, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return uint16(0x04 + (r - 'a')), false, true
	case r >= 'A' && r <= 'Z':
		return uint16(0x04 + (r - 'A')), true, true
	case r >= '1' && r <= '9':
		return uint16(0x1E + (r - '1')), false, true
	case r == '0':
		return 0x27, false, true
	}
	plain := map[rune]uint16{'\n': 0x28, '\r': 0x28, '\t': 0x2B, ' ': 0x2C, '-': 0x2D, '=': 0x2E, '[': 0x2F,
		']': 0x30, '\\': 0x31, ';': 0x33, '\'': 0x34, '`': 0x35, ',': 0x36, '.': 0x37, '/': 0x38}
	if u, ok := plain[r]; ok {
		return u, false, true
	}
	shifted := map[rune]uint16{'!': 0x1E, '@': 0x1F, '#': 0x20, '$': 0x21, '%': 0x22, '^': 0x23, '&': 0x24,
		'*': 0x25, '(': 0x26, ')': 0x27, '_': 0x2D, '+': 0x2E, '{': 0x2F, '}': 0x30, '|': 0x31, ':': 0x33,
		'"': 0x34, '~': 0x35, '<': 0x36, '>': 0x37, '?': 0x38}
	if u, ok := shifted[r]; ok {
		return u, true, true
	}
	return 0, false, false
}

type translator struct {
	in       input
	toViewer io.Writer // device messages back to the viewer (clipboard, acks)
	wmu      sync.Mutex
	log      io.Writer

	fingers map[uint64]int
	state   map[int]*fingerState
	gmu     sync.Mutex // serialises synthetic gestures
}

func newTranslator(in input, toViewer io.Writer, log io.Writer) *translator {
	return &translator{in: in, toViewer: toViewer, log: log, fingers: map[uint64]int{}, state: map[int]*fingerState{}}
}

func (t *translator) press(page, usage uint16) {
	t.in.Key(page, usage, true)
	time.Sleep(30 * time.Millisecond)
	t.in.Key(page, usage, false)
}

func (t *translator) chord(mod, usage uint16) {
	t.in.Key(pageKeyboard, mod, true)
	time.Sleep(15 * time.Millisecond)
	t.press(pageKeyboard, usage)
	time.Sleep(15 * time.Millisecond)
	t.in.Key(pageKeyboard, mod, false)
}

// swipe drags a dedicated finger from one point to another (used for the gestures that
// replace Android's Back, notification panel and scroll wheel).
func (t *translator) swipe(x0, y0, x1, y1 float64, dur time.Duration) {
	t.gmu.Lock()
	defer t.gmu.Unlock()
	const finger = 9
	steps := int(dur / (8 * time.Millisecond))
	if steps < 4 {
		steps = 4
	}
	t.in.Touch(0, finger, x0, y0)
	for i := 1; i <= steps; i++ {
		time.Sleep(dur / time.Duration(steps))
		f := float64(i) / float64(steps)
		t.in.Touch(2, finger, x0+(x1-x0)*f, y0+(y1-y0)*f)
	}
	time.Sleep(10 * time.Millisecond)
	t.in.Touch(1, finger, x1, y1)
}

// back: iOS has no Back key. Cmd+[ is the hardware-keyboard shortcut UIKit maps to
// "pop the navigation stack" and Safari to "previous page"; a synthetic left-edge swipe
// is not recognised (the edge recogniser wants flags only the real digitizer sets).
func (t *translator) back() { t.chord(usageCmd, 0x2F) }

func (t *translator) typeText(s string) {
	for _, r := range s {
		u, shift, ok := asciiToHID(r)
		if !ok {
			continue // non-ASCII goes through the clipboard path (Ctrl+V), not key events
		}
		if shift {
			t.in.Key(pageKeyboard, usageShift, true)
		}
		t.in.Key(pageKeyboard, u, true)
		t.in.Key(pageKeyboard, u, false)
		if shift {
			t.in.Key(pageKeyboard, usageShift, false)
		}
		time.Sleep(4 * time.Millisecond)
	}
}

// edgeZone matches the server: touches that begin this close to the left, right or bottom
// edge are flagged as edge touches so iOS recognises its edge gestures (Back, Home, app
// switcher, sliding along the home bar).
const edgeZone = 0.03

type fingerState struct {
	x, y float64
	edge bool
}

// touch forwards one touch event. iOS only accepts an edge swipe whose first movements
// are small, and a fast mouse drag arrives as a few large jumps, so for drags that began
// at an edge the gaps are filled with intermediate points.
func (t *translator) touch(action, finger int, x, y float64) {
	st := t.state[finger]
	switch action {
	case 0:
		t.state[finger] = &fingerState{x: x, y: y, edge: x <= edgeZone || x >= 1-edgeZone || y >= 1-edgeZone}
	case 2, 1:
		if st == nil {
			break
		}
		if st.edge {
			const step = 0.015
			dx, dy := x-st.x, y-st.y
			n := int(math.Max(math.Abs(dx), math.Abs(dy)) / step)
			if n > 40 {
				n = 40
			}
			for i := 1; i < n; i++ {
				f := float64(i) / float64(n)
				t.in.Touch(2, finger, st.x+dx*f, st.y+dy*f)
				time.Sleep(2 * time.Millisecond)
			}
		}
		st.x, st.y = x, y
		if action == 1 {
			delete(t.state, finger)
		}
	}
	t.in.Touch(action, finger, x, y)
}

func (t *translator) fingerFor(pointerID uint64, release bool) int {
	var slot int
	switch pointerID {
	case ^uint64(0), ^uint64(0) - 1: // mouse, generic finger
		slot = 0
	case ^uint64(0) - 2: // the viewer's "virtual finger" (pinch-to-zoom with Ctrl)
		slot = 1
	default:
		s, ok := t.fingers[pointerID]
		if !ok {
			used := map[int]bool{}
			for _, v := range t.fingers {
				used[v] = true
			}
			s = 2
			for used[s] && s < 8 {
				s++
			}
			t.fingers[pointerID] = s
		}
		if release {
			delete(t.fingers, pointerID)
		}
		slot = s
	}
	return slot
}

func (t *translator) keycode(action uint8, code uint32) {
	down := action == 0
	if u, ok := keycodeToHID[code]; ok {
		t.in.Key(pageKeyboard, u, down)
		return
	}
	if !down {
		return
	}
	switch code {
	case 3: // HOME
		t.press(pageConsumer, usageHome)
	case 4: // BACK
		t.back()
	case 187: // APP_SWITCH: double press of Home
		t.press(pageConsumer, usageHome)
		time.Sleep(90 * time.Millisecond)
		t.press(pageConsumer, usageHome)
	case 24:
		t.press(pageConsumer, usageVolUp)
	case 25:
		t.press(pageConsumer, usageVolDown)
	case 26, 223, 224: // POWER / SLEEP / WAKEUP
		t.press(pageConsumer, usagePower)
	case 82: // MENU (sent to "unlock"): Home wakes and unlocks a passcode-less phone
		t.press(pageConsumer, usageHome)
	}
}

func (t *translator) sendToViewer(b []byte) {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	t.toViewer.Write(b)
}

// DeviceClipboard forwards a clipboard change from the phone to the viewer.
func (t *translator) DeviceClipboard(text string) {
	b := make([]byte, 5, 5+len(text))
	b[0] = 0 // DEVICE_MSG_TYPE_CLIPBOARD
	binary.BigEndian.PutUint32(b[1:], uint32(len(text)))
	t.sendToViewer(append(b, text...))
}

// run consumes the viewer's control messages until the stream ends.
func (t *translator) run(r io.Reader) error {
	br := bufio.NewReader(r)
	read := func(n int) ([]byte, error) {
		b := make([]byte, n)
		_, err := io.ReadFull(br, b)
		return b, err
	}
	readString := func(lenBytes int, max uint32) (string, error) {
		lb, err := read(lenBytes)
		if err != nil {
			return "", err
		}
		var n uint32
		switch lenBytes {
		case 1:
			n = uint32(lb[0])
		case 2:
			n = uint32(binary.BigEndian.Uint16(lb))
		default:
			n = binary.BigEndian.Uint32(lb)
		}
		if n > max {
			return "", fmt.Errorf("control: string of %d bytes exceeds limit", n)
		}
		b, err := read(int(n))
		return string(b), err
	}
	for {
		typ, err := br.ReadByte()
		if err != nil {
			return err
		}
		switch typ {
		case msgInjectKeycode:
			b, err := read(13)
			if err != nil {
				return err
			}
			t.keycode(b[0], binary.BigEndian.Uint32(b[1:]))
		case msgInjectText:
			s, err := readString(4, 4096)
			if err != nil {
				return err
			}
			t.typeText(s)
		case msgInjectTouch:
			b, err := read(31)
			if err != nil {
				return err
			}
			action := b[0]
			pid := binary.BigEndian.Uint64(b[1:])
			x := float64(int32(binary.BigEndian.Uint32(b[9:])))
			y := float64(int32(binary.BigEndian.Uint32(b[13:])))
			w := float64(binary.BigEndian.Uint16(b[17:]))
			h := float64(binary.BigEndian.Uint16(b[19:]))
			if w <= 0 || h <= 0 {
				continue
			}
			var a int
			switch action {
			case 0, 5: // ACTION_DOWN, ACTION_POINTER_DOWN
				a = 0
			case 1, 3, 6: // ACTION_UP, ACTION_CANCEL, ACTION_POINTER_UP
				a = 1
			case 2: // ACTION_MOVE
				a = 2
			default: // hover events have no touchscreen meaning
				continue
			}
			t.touch(a, t.fingerFor(pid, a == 1), x/w, y/h)
		case msgInjectScroll:
			b, err := read(20)
			if err != nil {
				return err
			}
			x := float64(int32(binary.BigEndian.Uint32(b[0:])))
			y := float64(int32(binary.BigEndian.Uint32(b[4:])))
			w := float64(binary.BigEndian.Uint16(b[8:]))
			h := float64(binary.BigEndian.Uint16(b[10:]))
			hs := float64(int16(binary.BigEndian.Uint16(b[12:]))) / 32768 * 16
			vs := float64(int16(binary.BigEndian.Uint16(b[14:]))) / 32768 * 16
			if w <= 0 || h <= 0 {
				continue
			}
			nx, ny := x/w, y/h
			// Wheel up scrolls the content down, i.e. the finger drags downwards.
			go t.swipe(nx, ny, nx+hs*0.06, ny+vs*0.06, 60*time.Millisecond)
		case msgBackOrScreenOn:
			b, err := read(1)
			if err != nil {
				return err
			}
			if b[0] == 0 {
				t.back()
			}
		case msgExpandNotificationPanel:
			go t.swipe(0.2, 0.0, 0.2, 0.6, 220*time.Millisecond)
		case msgExpandSettingsPanel: // Control Centre: pull down from the top-right corner
			go t.swipe(0.92, 0.0, 0.92, 0.5, 220*time.Millisecond)
		case msgCollapsePanels:
			t.press(pageConsumer, usageHome)
		case msgGetClipboard:
			b, err := read(1)
			if err != nil {
				return err
			}
			if b[0] == 1 {
				t.chord(usageCmd, 0x06) // Cmd+C
			} else if b[0] == 2 {
				t.chord(usageCmd, 0x1B) // Cmd+X
			}
			time.Sleep(60 * time.Millisecond)
			t.in.RequestClipboard()
		case msgSetClipboard:
			b, err := read(9)
			if err != nil {
				return err
			}
			seq := binary.BigEndian.Uint64(b[0:])
			paste := b[8] != 0
			text, err := readString(4, 1<<20)
			if err != nil {
				return err
			}
			t.in.SetClipboard(text)
			if seq != 0 { // the viewer waits for this ack before sending its own Ctrl+V
				ack := make([]byte, 9)
				ack[0] = 1 // DEVICE_MSG_TYPE_ACK_CLIPBOARD
				binary.BigEndian.PutUint64(ack[1:], seq)
				time.Sleep(40 * time.Millisecond)
				t.sendToViewer(ack)
			}
			if paste {
				time.Sleep(60 * time.Millisecond)
				t.chord(usageCmd, 0x19) // Cmd+V
			}
		case msgSetDisplayPower:
			if _, err := read(1); err != nil { // iOS cannot blank the panel while staying awake
				return err
			}
		case msgUhidCreate:
			if _, err := read(6); err != nil {
				return err
			}
			if _, err := readString(1, 255); err != nil {
				return err
			}
			if _, err := readString(2, 65535); err != nil {
				return err
			}
		case msgUhidInput:
			if _, err := read(2); err != nil {
				return err
			}
			if _, err := readString(2, 65535); err != nil {
				return err
			}
		case msgUhidDestroy:
			if _, err := read(2); err != nil {
				return err
			}
		case msgStartApp:
			if _, err := readString(1, 255); err != nil {
				return err
			}
		case msgCameraSetTorch:
			if _, err := read(1); err != nil {
				return err
			}
		case msgResizeDisplay:
			if _, err := read(4); err != nil {
				return err
			}
		case msgScanFile:
			if _, err := readString(4, 4096); err != nil {
				return err
			}
		case msgResetVideo:
			t.in.RequestKeyframe()
		case msgRotateDevice, msgOpenHardKeyboardSettings, msgCameraZoomIn, msgCameraZoomOut:
			// no iPhone equivalent
		default:
			return fmt.Errorf("control: unknown message type %d", typ)
		}
	}
}
