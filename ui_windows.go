package main

import (
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	pRegisterClassEx  = user32.NewProc("RegisterClassExW")
	pCreateWindowEx   = user32.NewProc("CreateWindowExW")
	pDefWindowProc    = user32.NewProc("DefWindowProcW")
	pGetMessage       = user32.NewProc("GetMessageW")
	pTranslateMessage = user32.NewProc("TranslateMessage")
	pDispatchMessage  = user32.NewProc("DispatchMessageW")
	pIsDialogMessage  = user32.NewProc("IsDialogMessageW")
	pPostMessage      = user32.NewProc("PostMessageW")
	pPostQuit         = user32.NewProc("PostQuitMessage")
	pShowWindow       = user32.NewProc("ShowWindow")
	pDestroyWindow    = user32.NewProc("DestroyWindow")
	pMoveWindow       = user32.NewProc("MoveWindow")
	pSetWindowPos     = user32.NewProc("SetWindowPos")
	pSetWindowText    = user32.NewProc("SetWindowTextW")
	pGetWindowText    = user32.NewProc("GetWindowTextW")
	pSendMessage      = user32.NewProc("SendMessageW")
	pInvalidate       = user32.NewProc("InvalidateRect")
	pBeginPaint       = user32.NewProc("BeginPaint")
	pEndPaint         = user32.NewProc("EndPaint")
	pGetClientRect    = user32.NewProc("GetClientRect")
	pFillRect         = user32.NewProc("FillRect")
	pDrawText         = user32.NewProc("DrawTextW")
	pFrameRect        = user32.NewProc("FrameRect")
	pSetCursor        = user32.NewProc("SetCursor")
	pSetViewportOrg   = gdi32.NewProc("SetViewportOrgEx")
	pDrawFocusRect    = user32.NewProc("DrawFocusRect")
	pSetFocus         = user32.NewProc("SetFocus")
	pSetCapture       = user32.NewProc("SetCapture")
	pReleaseCapture   = user32.NewProc("ReleaseCapture")
	pLoadCursor       = user32.NewProc("LoadCursorW")
	pLoadIcon         = user32.NewProc("LoadIconW")
	pGetDpiForSystem  = user32.NewProc("GetDpiForSystem")
	pOpenClipboard    = user32.NewProc("OpenClipboard")
	pEmptyClipboard   = user32.NewProc("EmptyClipboard")
	pSetClipboardData = user32.NewProc("SetClipboardData")
	pCloseClipboard   = user32.NewProc("CloseClipboard")
	pGetWindowRect    = user32.NewProc("GetWindowRect")
	pClientToScreen   = user32.NewProc("ClientToScreen")
	pGetKeyState      = user32.NewProc("GetKeyState")
	pScreenToClient   = user32.NewProc("ScreenToClient")
	pGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	pGlobalLock       = kernel32.NewProc("GlobalLock")
	pGlobalUnlock     = kernel32.NewProc("GlobalUnlock")
	pCreateFont       = gdi32.NewProc("CreateFontW")
	pCreateBrush      = gdi32.NewProc("CreateSolidBrush")
	pSetTextColor     = gdi32.NewProc("SetTextColor")
	pSetBkMode        = gdi32.NewProc("SetBkMode")
	pSetBkColor       = gdi32.NewProc("SetBkColor")
	pCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	pStretchDIBits    = gdi32.NewProc("StretchDIBits")
	pGetClipBox       = gdi32.NewProc("GetClipBox")
	pForeground       = user32.NewProc("GetForegroundWindow")
	pSetStretchMode   = gdi32.NewProc("SetStretchBltMode")
)

const (
	ink    = 0x1A1614 // colours are 0xBBGGRR
	white  = 0xFFFFFF
	orange = 0x3D8AFF
	blue   = 0xFFB88D
	red    = 0x1D12B3

	idHost = 100 + iota
	idControl
	idRemove
	idFreshPw
	idBack
	idConnect
	idAddr
	idPw
	idPwShown
	idKeep
	idAgain
	idLock
	idCopy
	idLeave
	idStop
	idDone
	idAdd
	idSearch
	idAll
	idAsk
	idCancel
	idAllow
	idDeny
	idAllowed
	idSend
	idShareA
	idShareB
	idNap
	idStart
	idTray
	idQuit
	idDark
	idRestart
	idPower
	idPad
	idSound
	idFresh
	idUpdate
	idSaveName
	idOwnName
	idNewName

	idFound   = 200  // and up: PCs found on the network
	idCard    = 1000 // and up: one of each per PC
	idSwitch  = 1100
	idForget  = 1200
	idSide    = 1300
	idTakeOff = 1400
	idRename  = 1500
	maxPCs    = 24
	maxFound  = 6
)

type wndClass struct {
	Size, Style               uint32
	Proc                      uintptr
	ClsExtra, WndExtra        int32
	Inst, Icon, Cursor, Brush uintptr
	Menu, Name                *uint16
	IconSm                    uintptr
}
type message struct {
	Hwnd           uintptr
	Msg            uint32
	WParam, LParam uintptr
	Time           uint32
	Pt             point
	_              uint32
}
type paintStruct struct {
	DC    uintptr
	Erase int32
	Paint rect
	Rest  [40]byte
}
type drawItem struct {
	Type, ID, Item, Action, State uint32
	Hwnd, DC                      uintptr
	Rc                            rect
	Data                          uintptr
}

type window struct {
	hwnd   uintptr
	dpi    int
	fonts  map[[2]int]uintptr
	kids   map[int]uintptr
	labels map[int]string
	page   string
	msg    string
	pw     string
	addrs  []string
	held   map[int][2]int
	pilled bool
	copied time.Time

	pcs      []*device
	big      *device                // the one being controlled
	bigNow   atomic.Pointer[device] // the same, for the one reading the controllers
	trying   *device                // just typed in, not yet known to work
	editing  *device                // getting a new password
	naming   *device                // getting another name
	seen     []found
	looking  bool
	padsHere atomic.Int32 // Xbox controllers plugged into this PC
	oldPtr   rect
	list     []pass        // PCs allowed to control this one
	code     string        // while asking to be allowed
	asked    string        // the PC being asked
	stop     chan struct{} // closes when the person cancels
	todo     []func()      // for the window's own thread

	eaten       int
	wakes       string // on the ready page: how likely Wake is to work
	tray        *tray  // only in the app itself, not while setting up
	copiedThere func() // the clipboard helper's: something was copied
	strip2      struct {
		text          string
		part          float64
		first, second string
	}

	mu     sync.Mutex
	dirty  map[*device]image.Rectangle
	posted bool
}

var (
	win     *window
	pillWin *window
	askWin  *window // the Allow pop-up
	trayWin *window // owns the icon by the clock
	brushes = map[int]uintptr{}
)

func brush(c int) uintptr {
	if brushes[c] == 0 {
		brushes[c], _, _ = pCreateBrush.Call(uintptr(c))
	}
	return brushes[c]
}

func (w *window) s(v int) int { return v * w.dpi / 96 }
func (w *window) font(size, weight int) uintptr {
	k := [2]int{size, weight}
	if w.fonts[k] == 0 {
		w.fonts[k], _, _ = pCreateFont.Call(uintptr(-w.s(size)), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, u("Segoe UI"))
	}
	return w.fonts[k]
}
func (w *window) size() (int, int) {
	var r rect
	pGetClientRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	return int(r.R), int(r.B)
}
func fill(dc uintptr, x, y, wd, h, c int) {
	r := rect{int32(x), int32(y), int32(x + wd), int32(y + h)}
	pFillRect.Call(dc, uintptr(unsafe.Pointer(&r)), brush(c))
}

// text draws and says how tall it came out. flags: 0x10 wrap is always on.
func (w *window) text(dc uintptr, s string, x, y, wd, size, weight, colour int, flags uintptr) int {
	pSelectObject.Call(dc, w.font(size, weight))
	pSetTextColor.Call(dc, uintptr(colour))
	pSetBkMode.Call(dc, 1)
	r := rect{int32(x), int32(y), int32(x + wd), int32(y + 4000)}
	h, _, _ := pDrawText.Call(dc, u(s), ^uintptr(0), uintptr(unsafe.Pointer(&r)), 0x810|flags) // WORDBREAK|NOPREFIX
	return int(int32(h))
}

func (w *window) kid(id int, class, label string, style uintptr, size, weight int) uintptr {
	h, _, _ := pCreateWindowEx.Call(0, u(class), u(label), 0x50010000|style, 0, 0, 10, 10, w.hwnd, uintptr(id), 0, 0)
	pSendMessage.Call(h, 0x30, w.font(size, weight), 1)
	w.kids[id], w.labels[id] = h, label
	return h
}
func (w *window) button(id int, label string) { w.kid(id, "BUTTON", label, 0xB, 16, 700) }
func (w *window) put(id, x, y, wd, h int) {
	if k := w.kids[id]; k != 0 {
		pSetWindowPos.Call(k, 0, uintptr(x), uintptr(y), uintptr(wd), uintptr(h), 0x114) // same order, no activate, draw it afresh
	}
}
func (w *window) value(id int) string {
	var b [256]uint16
	pGetWindowText.Call(w.kids[id], uintptr(unsafe.Pointer(&b[0])), 256)
	return windows.UTF16ToString(b[:])
}

func (w *window) show(page string) {
	old := w.kids
	w.kids, w.labels = map[int]uintptr{}, map[int]string{}
	w.page = page
	for _, h := range old {
		pDestroyWindow.Call(h)
	}
	if page != "big" {
		w.release()
		w.big = nil
	}
	for _, d := range w.pcs {
		d.view(d == w.big)
	}
	w.bigNow.Store(w.big)
	switch page {
	case "home":
		w.optionKids()
		w.button(idHost, "")
		w.button(idControl, "")
		if _, err := os.Stat(home()); err == nil {
			w.button(idRemove, "Remove from this PC")
			w.button(idAllowed, "Allowed PCs")
		}
	case "asking":
		w.button(idCancel, "Cancel")
	case "allowed":
		for i := range w.list {
			w.button(idTakeOff+i, "Remove")
		}
		w.button(idDone, "Close this window")
	case "ready":
		if w.pw != "" {
			w.kid(idPwShown, "EDIT", w.pw, 0x880, 34, 700)
		} else {
			w.button(idFreshPw, "Make a new password")
		}
		w.button(idDone, "Close this window")
		w.button(idAllowed, "Allowed PCs")
		w.button(idRemove, "Remove from this PC")
	case "trouble":
		w.button(idAgain, "Try again")
		w.button(idRemove, "Remove from this PC")
	case "wall":
		for i, d := range w.pcs {
			d.mu.Lock()
			label := d.doing()
			d.mu.Unlock()
			w.button(idCard+i, d.label())
			w.button(idSwitch+i, label)
			w.button(idForget+i, "Forget")
			w.button(idRename+i, "Rename")
		}
		w.button(idAdd, "Add a PC")
		w.button(idHost, "Let this PC be controlled")
		w.optionKids()
	case "name":
		w.naming.mu.Lock()
		name := w.naming.label()
		w.naming.mu.Unlock()
		w.kid(idNewName, "EDIT", name, 0x800080, 24, 600)
		pSendMessage.Call(w.kids[idNewName], 0xC5, 40, 0) // no longer than this
		w.button(idSaveName, "Save")
		w.button(idOwnName, "Use its own name")
		w.button(idBack, "Back")
		w.put(idNewName, 0, 0, w.s(560), w.s(38)) // wide before the text is picked, or it scrolls out of sight
		pSetFocus.Call(w.kids[idNewName])
		pSendMessage.Call(w.kids[idNewName], 0xB1, 0, ^uintptr(0)) // all of it picked, ready to type over
	case "add":
		addr, pw := "", ""
		if d := w.editing; d != nil {
			addr = d.Addr
		} else if d := w.trying; d != nil {
			addr, pw = d.Addr, d.Password
			if _, _, ok := isKey(pw); ok {
				pw = ""
			}
		}
		w.kid(idAddr, "EDIT", addr, 0x800080, 24, 600)
		w.kid(idPw, "EDIT", pw, 0x800080, 24, 600)
		w.kid(idKeep, "BUTTON", "Remember this PC", 3, 17, 600)
		pSendMessage.Call(w.kids[idKeep], 0xF1, 1, 0)
		w.button(idConnect, "Connect")
		w.button(idAsk, "Ask to be allowed")
		w.button(idBack, "Back")
		w.button(idSearch, "Look again")
		for i, f := range w.seen {
			if i < maxFound {
				w.button(idFound+i, f.name)
			}
		}
		if addr == "" {
			pSetFocus.Call(w.kids[idAddr])
		} else {
			pSetFocus.Call(w.kids[idPw])
		}
	case "big":
		w.button(idAll, "All PCs")
		w.button(idDark, w.darkLabel())
		w.button(idLock, "Lock")
		w.button(idCopy, "Copy speed")
		w.button(idSend, "Send files")
		w.button(idNap, w.napLabel())
		w.button(idRestart, "Restart")
		w.button(idPower, "Shut down")
		w.button(idPad, "Controller")
		w.button(idSound, w.soundLabel())
		w.button(idShareA, "")
		w.button(idShareB, "")
		w.strip2.text, w.strip2.first, w.strip2.second = "", "", ""
		w.tellShare()
		w.button(idLeave, "Disconnect")
		if len(w.pcs) > 1 {
			for i, d := range w.pcs {
				if d != w.big {
					w.button(idSide+i, d.label())
				}
			}
		}
		pSetFocus.Call(w.hwnd)
	}
	w.layout()
	pInvalidate.Call(w.hwnd, 0, 1)
}

// grid picks how many cards go side by side so that all of them fit without scrolling.
func grid(n, W, H, gap, foot int) (cols, cw, ch int) {
	for c := 1; c <= max(n, 1); c++ {
		rows := (n + c - 1) / c
		wd := (W - gap*(c+1)) / c
		ht := wd * 9 / 16
		if most := (H-gap*(rows+1))/max(rows, 1) - foot; ht > most {
			ht = most
			wd = ht * 16 / 9
		}
		if wd > cw {
			cols, cw, ch = c, wd, ht
		}
	}
	return max(cols, 1), max(cw, 10), max(ch, 10)
}

func (w *window) card(i int) (x, y, cw, ch int) {
	W, H := w.size()
	s := w.s
	top := s(84)
	cols, cw, ch := grid(len(w.pcs), W, H-top-s(optionsHeight), s(20), s(108))
	if most := s(560); cw > most {
		cw, ch = most, most*9/16
	}
	return s(20) + i%cols*(cw+s(20)), top + i/cols*(ch+s(128)), cw, ch
}

func (w *window) layout() {
	W, H := w.size()
	s := w.s
	switch w.page {
	case "home":
		foot := H - s(64+optionsHeight)
		w.putOptions(foot)
		w.put(idHost, 0, 0, W/2, foot)
		w.put(idControl, W/2, 0, W-W/2, foot)
		foot = H - s(64)
		w.put(idRemove, W-s(240), foot+s(10), s(220), s(44))
		w.put(idAllowed, W-s(406), foot+s(10), s(156), s(44))
	case "asking":
		w.put(idCancel, s(48), H-s(80), s(150), s(48))
	case "allowed":
		for i := range w.list {
			x, y, wd := w.row(i)
			w.put(idTakeOff+i, x+wd-s(122), y+s(10), s(110), s(42))
		}
		w.put(idDone, s(48), H-s(80), s(210), s(48))
	case "ready":
		w.put(idPwShown, s(72), s(246), s(420), s(48))
		w.put(idFreshPw, s(72), s(248), s(230), s(48))
		w.put(idDone, s(48), H-s(80), s(210), s(48))
		w.put(idAllowed, s(274), H-s(80), s(160), s(48))
		w.put(idRemove, s(450), H-s(80), s(230), s(48))
	case "trouble":
		w.put(idAgain, s(48), H-s(80), s(150), s(48))
		w.put(idRemove, s(214), H-s(80), s(230), s(48))
	case "wall":
		w.put(idHost, W-s(290), s(20), s(270), s(46))
		w.put(idAdd, W-s(430), s(20), s(128), s(46))
		w.putOptions(H - s(optionsHeight))
		for i := range w.pcs {
			x, y, cw, ch := w.card(i)
			w.put(idCard+i, x, y, cw, ch)
			half := (cw - s(8)) / 2
			w.put(idSwitch+i, x, y+ch+s(56), half, s(42))
			w.put(idForget+i, x+cw-half, y+ch+s(56), half, s(42))
			w.put(idRename+i, x+cw-s(76), y+ch+s(8), s(76), s(40))
		}
	case "name":
		w.put(idNewName, s(52), s(158), s(560), s(38))
		w.put(idSaveName, s(28), s(236), s(150), s(52))
		w.put(idOwnName, s(194), s(236), s(220), s(52))
		w.put(idBack, s(430), s(236), s(110), s(52))
	case "add":
		l := s(420)
		w.put(idSearch, l-s(142), s(104), s(142), s(42))
		for i := 0; i < maxFound; i++ {
			w.put(idFound+i, s(28), s(158)+i*s(66), l-s(28), s(58))
		}
		x := l + s(28)
		w.put(idAddr, x+s(24), s(148), W-x-s(76), s(36))
		w.put(idPw, x+s(24), s(232), W-x-s(76), s(36))
		w.put(idKeep, x+s(24), s(284), s(260), s(36))
		w.put(idConnect, x, s(350), s(170), s(52))
		w.put(idAsk, x+s(186), s(350), s(220), s(52))
		w.put(idBack, x+s(422), s(350), s(110), s(52))
	case "big":
		w.put(idAll, s(12), s(9), s(100), s(42))
		w.put(idLeave, W-s(146), s(9), s(134), s(42))
		w.put(idCopy, W-s(288), s(9), s(132), s(42))
		w.put(idSend, W-s(418), s(9), s(120), s(42))
		for i, id := range []int{idSound, idDark, idLock, idNap, idRestart, idPower, idPad} {
			w.put(id, s(12)+i*s(controlWide+10), s(60), s(controlWide), s(38))
		}
		show := func(id int, label string, right int) int {
			if label == "" {
				pShowWindow.Call(w.kids[id], 0)
				return right
			}
			wd := s(150)
			w.put(id, right-wd, H-s(stripHeight)+s(9), wd, s(40))
			pShowWindow.Call(w.kids[id], 8) // show, without taking the keyboard
			return right - wd - s(10)
		}
		show(idShareA, w.strip2.first, show(idShareB, w.strip2.second, W-s(12)))
		n := 0
		cw := w.strip() - s(20)
		ch := cw*9/16 + s(28)
		for i := range w.pcs {
			if w.kids[idSide+i] != 0 {
				w.put(idSide+i, W-cw-s(10), s(barHeight)+s(10)+n*(ch+s(10)), cw, ch)
				n++
			}
		}
	}
	if w.page == "ask" {
		w.put(idDeny, s(28), H-s(76), s(170), s(52))
		w.put(idAllow, W-s(198), H-s(76), s(170), s(52))
	}
	if w.pilled {
		w.put(idStop, W-s(84), s(5), s(78), H-s(10))
	}
	pInvalidate.Call(w.hwnd, 0, 0)
}

const (
	barHeight   = 108 // two rows: this window, then that PC
	controlWide = 96
	stripHeight = 58
)

// foot is how much the strip about files takes at the bottom, when there's something to say.
func (w *window) foot() int {
	if w.page == "big" && w.strip2.text != "" {
		return w.s(stripHeight)
	}
	return 0
}

// strip is the width of the column of mini windows beside the big picture.
func (w *window) strip() int {
	if len(w.pcs) < 2 {
		return 0
	}
	_, H := w.size()
	n := len(w.pcs) - 1
	most := ((H-w.foot()-w.s(barHeight)-w.s(10))/n - w.s(38)) * 16 / 9
	return min(max(most, w.s(60)), w.s(220)) + w.s(20)
}

// view is where the other PC's picture goes, keeping its shape.
func (w *window) view(pw, ph int) (x, y, wd, h int) {
	W, H := w.size()
	top := w.s(barHeight)
	W -= w.strip()
	H -= top + w.foot()
	if pw == 0 || ph == 0 || W <= 0 || H <= 0 {
		return 0, top, max(W, 1), max(H, 1)
	}
	wd, h = W, W*ph/pw
	if h > H {
		wd, h = H*pw/ph, H
	}
	return (W - wd) / 2, top + (H-h)/2, max(wd, 1), max(h, 1)
}

func (w *window) paint(dc uintptr, W, H int) {
	s := w.s
	switch {
	case w.pilled:
		fill(dc, 0, 0, W, H, orange)
		w.text(dc, w.msg, s(14), s(9), W-s(104), 15, 700, ink, 0x8020)
	case w.page == "ask":
		question.Lock()
		name, ip, code := question.name, question.ip, question.code
		question.Unlock()
		fill(dc, 0, 0, W, H, ink)
		fill(dc, s(4), s(4), W-s(8), H-s(8), orange)
		w.text(dc, "Allow "+name+" to control this PC?", s(28), s(24), W-s(56), 24, 700, ink, 0x8020)
		fill(dc, s(28), s(72), W-s(56), s(92), white)
		w.text(dc, spaced(code), s(28), s(82), W-s(56), 52, 700, ink, 1)
		w.text(dc, "Press Allow only if "+name+" shows this same number right now. After that it connects with no password, even with nobody here.", s(28), s(180), W-s(56), 17, 400, ink, 0)
		w.text(dc, "Its address is "+ip, s(28), s(254), W-s(56), 14, 400, ink, 0x8020)
	case w.page == "asking":
		fill(dc, 0, 0, W, H, blue)
		if w.code == "" {
			w.text(dc, "Asking "+w.asked, s(48), s(34), W-s(96), 34, 700, ink, 0x8020)
			break
		}
		w.text(dc, "Press Allow on "+w.asked, s(48), s(34), W-s(96), 34, 700, ink, 0x8020)
		fill(dc, s(48), s(100), W-s(96), s(180), white)
		w.text(dc, spaced(w.code), s(48), s(124), W-s(96), 100, 700, ink, 1)
		w.text(dc, "A question is on its screen now. Check that it shows this same number, then press Allow there.\n\nIf that PC is locked, sign in there first. You only do this once. It waits five minutes.", s(48), s(304), W-s(96), 20, 400, ink, 0)
	case w.page == "allowed":
		fill(dc, 0, 0, W, H, orange)
		w.text(dc, "PCs allowed to control this one", s(48), s(34), W-s(96), 34, 700, ink, 0)
		if len(w.list) == 0 {
			w.text(dc, "None yet. A PC joins this list when someone here presses Allow. PCs that use the password aren't listed.", s(48), s(104), W-s(96), 17, 400, ink, 0)
		}
		for i, p := range w.list {
			x, y, wd := w.row(i)
			fill(dc, x, y, wd, s(62), white)
			w.text(dc, p.Name, x+s(16), y+s(9), wd-s(154), 18, 700, ink, 0x8020)
			w.text(dc, "Since "+p.Since.Format("2-Jan-2006"), x+s(16), y+s(34), wd-s(154), 14, 400, ink, 0x8020)
		}
		if w.msg != "" {
			w.text(dc, w.msg, s(48), H-s(112), W-s(96), 16, 600, ink, 0x8020)
		}
	case w.page == "home":
		fill(dc, 0, 0, W, H, white)
		w.text(dc, "Next Room "+version, s(20), H-s(42), W-s(280), 15, 400, ink, 0)
	case w.page == "wait":
		fill(dc, 0, 0, W, H, orange)
		w.text(dc, w.msg, s(48), s(44), W-s(96), 32, 700, ink, 0)
	case w.page == "ready":
		fill(dc, 0, 0, W, H, orange)
		w.text(dc, "This PC is ready", s(48), s(34), W-s(96), 34, 700, ink, 0)
		fill(dc, s(48), s(100), W-s(96), s(214), white)
		w.text(dc, "Address", s(72), s(116), s(400), 15, 400, ink, 0)
		w.text(dc, strings.Join(w.addrs, "  or  "), s(72), s(136), W-s(144), 34, 700, ink, 0)
		label, more := "Password", "On your other PC, open this same app and press Control another PC. This PC shows up in its list, so you type the password once, or press Allow here instead. Write the password down, because it isn't shown again."
		if w.pw == "" {
			label, more = "It keeps the password it had. Lost it? A new one replaces it.", "On your other PC, open this same app and press Control another PC. This PC shows up in its list, so you type the password once, or press Allow here instead."
		}
		w.text(dc, label, s(72), s(222), s(700), 15, 400, ink, 0)
		w.text(dc, more+"\n\nYou can leave this PC now. Keep it plugged in, with the lid open if it's a laptop.\n\n"+w.wakes, s(48), s(334), W-s(96), 17, 400, ink, 0)
	case w.page == "trouble":
		fill(dc, 0, 0, W, H, orange)
		h := w.text(dc, "That didn't work", s(48), s(34), W-s(96), 34, 700, ink, 0)
		fill(dc, s(48), s(54)+h, W-s(96), s(200), white)
		w.text(dc, w.msg, s(72), s(74)+h, W-s(144), 17, 600, red, 0)
	case w.page == "wall":
		fill(dc, 0, 0, W, H, blue)
		w.text(dc, "Your PCs", s(20), s(18), s(400), 34, 700, ink, 0)
		for i, d := range w.pcs {
			x, y, cw, ch := w.card(i)
			d.mu.Lock()
			name, line := d.label(), "Live. Press the picture to control it"
			if d.off && d.stuck == "" {
				line = "Press the picture to control it"
			} else if !d.live {
				line = d.why
			} else if d.locked {
				line = "Locked. Press the picture to sign in"
			}
			if t, _, _, _ := d.news(time.Now()); t != "" {
				line = t
			}
			d.mu.Unlock()
			w.text(dc, name, x, y+ch+s(5), cw-s(84), 18, 700, ink, 0x8020)
			w.text(dc, line, x, y+ch+s(29), cw-s(84), 14, 400, ink, 0x8020)
		}
	case w.page == "name":
		fill(dc, 0, 0, W, H, blue)
		w.naming.mu.Lock()
		own := w.naming.Name
		if own == "" {
			own = w.naming.Addr
		}
		w.naming.mu.Unlock()
		w.text(dc, "What do you want to call it?", s(28), s(26), W-s(56), 34, 700, ink, 0)
		w.text(dc, "It calls itself "+own+". The new name only shows on this PC.", s(28), s(84), W-s(56), 17, 400, ink, 0)
		fill(dc, s(28), s(128), s(608), s(88), white)
	case w.page == "add":
		fill(dc, 0, 0, W, H, blue)
		l := s(420)
		title := "Add a PC"
		if w.editing != nil {
			title = "Connect to " + w.editing.label() + " again"
		}
		w.text(dc, title, s(28), s(26), W-s(56), 34, 700, ink, 0)
		t := "Found on your network"
		if w.looking {
			t = "Looking"
		}
		w.text(dc, t, s(28), s(114), s(240), 17, 700, ink, 0)
		if !w.looking && len(w.seen) == 0 {
			w.text(dc, "Nothing new yet. On the other PC, open Next Room and press Let this PC be controlled, then press Look again.", s(28), s(164), l-s(28), 16, 400, ink, 0)
		}
		x := l + s(28)
		fill(dc, x, s(104), W-x-s(28), s(228), white)
		w.text(dc, "Address", x+s(24), s(122), s(400), 15, 400, ink, 0)
		w.text(dc, "Password", x+s(24), s(206), s(400), 15, 400, ink, 0)
		if w.msg != "" {
			fill(dc, x, s(420), W-x-s(28), s(96), white)
			w.text(dc, w.msg, x+s(24), s(434), W-x-s(76), 17, 600, red, 0)
		} else {
			w.text(dc, "No password? Press Ask to be allowed, then press Allow on that PC. You only do it once.", x, s(424), W-x-s(28), 17, 400, ink, 0)
		}
	case w.page == "big":
		w.paintBig(dc, W, H)
	}
}

func (w *window) paintBig(dc uintptr, W, H int) {
	s, d := w.s, w.big
	top := s(barHeight)
	d.mu.Lock()
	defer d.mu.Unlock()
	fill(dc, 0, 0, W, top, blue)
	line := d.why
	if d.live {
		line = d.speed()
	}
	if time.Since(w.copied) < 3*time.Second {
		line = "Copied. Paste it to me in the chat."
	}
	w.text(dc, d.label(), s(126), s(8), W-s(558), 18, 700, ink, 0x8020)
	w.text(dc, line, s(126), s(32), W-s(558), 14, 400, ink, 0x8020)
	t := d.screenLine()
	if t == "" {
		t = d.deaf
	}
	if t == "" {
		t = d.padLine(int(w.padsHere.Load()))
	}
	if t != "" {
		x := s(12) + 7*s(controlWide+10) + s(4)
		w.text(dc, t, x, s(62), W-x-s(12), 13, 600, ink, 0)
	}
	if f := w.foot(); f > 0 {
		H -= f
		fill(dc, 0, H, W, f, white)
		wd := W - s(28)
		for _, l := range []string{w.strip2.first, w.strip2.second} {
			if l != "" {
				wd -= s(160)
			}
		}
		y := H + s(18)
		if w.strip2.part >= 0 {
			y = H + s(9)
			fill(dc, s(14), H+s(37), wd, s(10), 0xDDDDDD)
			fill(dc, s(14), H+s(37), int(float64(wd)*min(w.strip2.part, 1)), s(10), orange)
		}
		w.text(dc, w.strip2.text, s(14), y, wd, 16, 700, ink, 0x8020)
	}
	x, y, wd, h := w.view(d.pic.w, d.pic.h)
	side := w.strip()
	if d.pic.px == nil || !d.live {
		fill(dc, 0, top, W, H-top, ink)
		t := "Connecting"
		if d.why != "" {
			t = d.why
		}
		w.text(dc, t, 0, top+(H-top)/2-s(20), W-side, 24, 700, white, 1)
		return
	}
	fill(dc, 0, top, x, H-top, ink)
	fill(dc, x+wd, top, W-x-wd, H-top, ink)
	fill(dc, x, top, wd, y-top, ink)
	fill(dc, x, y+h, wd, H-y-h, ink)
	d.drawFast(dc, x, y, wd, h)
	if d.guest {
		if r := w.pointerBox(d); r != (rect{}) {
			pDrawIconEx.Call(dc, uintptr(r.L), uintptr(r.T), pointerHandles[1], 0, 0, 0, 0, 3)
		}
	}
}

func (w *window) pointerBox(d *device) rect {
	if !d.guest || d.pic.w == 0 {
		return rect{}
	}
	x, y, wd, h := w.view(d.pic.w, d.pic.h)
	l, t := int32(x+d.px*wd/65536), int32(y+d.py*h/65536)
	return rect{l, t, l + int32(w.s(48)), t + int32(w.s(48))}
}

// draw puts the picture at a place on the window. The caller holds the device's lock.
func (d *device) draw(dc uintptr, x, y, wd, h int) {
	bi := dib(d.pic.w, d.pic.h)
	mode := uintptr(4) // HALFTONE, the smooth one
	if wd == d.pic.w && h == d.pic.h {
		mode = 3
	}
	pSetStretchMode.Call(dc, mode)
	pStretchDIBits.Call(dc, uintptr(x), uintptr(y), uintptr(wd), uintptr(h), 0, 0, uintptr(d.pic.w), uintptr(d.pic.h),
		uintptr(unsafe.Pointer(&d.pic.px[0])), uintptr(unsafe.Pointer(&bi)), 0, 0x00CC0020)
}

// drawFast is draw for the big picture. Windows' own smooth scaling redoes the whole picture
// each time, so this uses the glass, which only redoes what changed.
func (d *device) drawFast(dc uintptr, x, y, wd, h int) {
	if wd <= 0 || h <= 0 {
		return
	}
	start := time.Now()
	px := d.pic.px
	if wd != d.pic.w || h != d.pic.h {
		d.glass.show(&d.pic, wd, h)
		px = d.glass.px
	}
	var c rect // only the part being repainted
	pGetClipBox.Call(dc, uintptr(unsafe.Pointer(&c)))
	l, t := max(int(c.L)-x, 0), max(int(c.T)-y, 0)
	r, b := min(int(c.R)-x, wd), min(int(c.B)-y, h)
	if l < r && t < b {
		bi := dib(wd, b-t)
		pStretchDIBits.Call(dc, uintptr(x+l), uintptr(y+t), uintptr(r-l), uintptr(b-t), uintptr(l), 0, uintptr(r-l), uintptr(b-t),
			uintptr(unsafe.Pointer(&px[t*wd*4])), uintptr(unsafe.Pointer(&bi)), 0, 0x00CC0020)
	}
	d.drawMS = d.drawMS*0.9 + ms(time.Since(start))*0.1
}

// drawMini fills a mini window: the live picture, or a plain square with what's wrong.
func (w *window) drawMini(it *drawItem, d *device, named bool) {
	W, H := int(it.Rc.R), int(it.Rc.B)
	mem, _, _ := pCreateCompatibleDC.Call(it.DC)
	bmp, _, _ := pCompatibleBitmap.Call(it.DC, uintptr(max(W, 1)), uintptr(max(H, 1)))
	old, _, _ := pSelectObject.Call(mem, bmp)
	foot := 0
	if named {
		foot = w.s(28)
	}
	d.mu.Lock()
	fill(mem, 0, 0, W, H, ink)
	ph := H - foot
	if d.live && d.pic.px != nil {
		wd, h := W, W*d.pic.h/max(d.pic.w, 1)
		if h > ph {
			wd, h = ph*d.pic.w/d.pic.h, ph
		}
		if wd > 0 && h > 0 {
			d.draw(mem, (W-wd)/2, (ph-h)/2, wd, h)
		}
	} else {
		t := d.why
		if t == "" {
			t = "Connecting"
		}
		if ph > w.s(40) {
			w.text(mem, t, w.s(10), ph/2-w.s(12), W-w.s(20), 15, 600, white, 1)
		}
	}
	if named {
		fill(mem, 0, ph, W, foot, white)
		w.text(mem, d.label(), w.s(8), ph+w.s(5), W-w.s(16), 13, 700, ink, 0x8020)
	}
	d.mu.Unlock()
	if it.State&0x10 != 0 {
		for i := 0; i < w.s(4); i++ {
			r := rect{int32(i), int32(i), int32(W - i), int32(H - i)}
			pFrameRect.Call(mem, uintptr(unsafe.Pointer(&r)), brush(orange))
		}
	}
	pBitBlt.Call(it.DC, 0, 0, uintptr(W), uintptr(H), mem, 0, 0, 0x00CC0020)
	pSelectObject.Call(mem, old)
	pDeleteObject.Call(bmp)
	pDeleteDC.Call(mem)
}

func (w *window) drawButton(d *drawItem) {
	s := w.s
	W, H := int(d.Rc.R), int(d.Rc.B)
	down := d.State&1 != 0
	if i := int(d.ID) - idCard; i >= 0 && i < len(w.pcs) {
		w.drawMini(d, w.pcs[i], false)
		return
	}
	if i := int(d.ID) - idSide; i >= 0 && i < len(w.pcs) {
		w.drawMini(d, w.pcs[i], true)
		return
	}
	if i := int(d.ID) - idFound; i >= 0 && i < len(w.seen) && d.ID < idCard {
		f := w.seen[i]
		name, sub := f.name, f.addr
		if f.id == "" {
			name, sub = f.addr, "Has the older version. Open "+version+" there first"
		}
		bg := white
		if down {
			bg = 0xDDDDDD
		}
		fill(d.DC, 0, 0, W, H, bg)
		w.text(d.DC, name, s(16), s(7), W-s(32), 18, 700, ink, 0x8020)
		w.text(d.DC, sub, s(16), s(32), W-s(32), 14, 400, ink, 0x8020)
		if d.State&0x10 != 0 {
			r := rect{int32(s(3)), int32(s(3)), int32(W - s(3)), int32(H - s(3))}
			pDrawFocusRect.Call(d.DC, uintptr(unsafe.Pointer(&r)))
		}
		return
	}
	id := int(d.ID)
	if id == idHost && w.page != "home" {
		id = -1
	}
	switch id {
	case idHost, idControl:
		bg, title, sub := orange, "Let this PC be controlled", "Get a password to type on your other PC."
		if id == idControl {
			bg, title, sub = blue, "Control another PC", "Add your PCs once, then see them all live."
		}
		fill(d.DC, 0, 0, W, H, bg)
		h := w.text(d.DC, title, s(36), H/2-s(60), W-s(72), 34, 700, ink, 0)
		w.text(d.DC, sub, s(36), H/2-s(50)+h, W-s(72), 17, 400, ink, 0)
	default:
		solid := d.ID == idAdd || d.ID == idUpdate || d.ID == idSaveName || d.ID == idConnect || d.ID == idDone || d.ID == idAgain || d.ID == idLeave || d.ID == idStop || d.ID == idAsk || d.ID == idAllow || d.ID == idShareA
		bg := white
		fill(d.DC, 0, 0, W, H, ink)
		if !solid {
			if down {
				bg = 0xDDDDDD
			}
			fill(d.DC, s(2), s(2), W-s(4), H-s(4), bg)
		}
		fg := ink
		if solid {
			fg = white
		}
		size := 16
		if W < s(110) {
			size = 13
		}
		w.text(d.DC, w.labels[int(d.ID)], 0, (H-s(size+6))/2, W, size, 700, fg, 0x8021)
	}
	if d.State&0x10 != 0 {
		r := rect{int32(s(5)), int32(s(5)), int32(W - s(5)), int32(H - s(5))}
		pDrawFocusRect.Call(d.DC, uintptr(unsafe.Pointer(&r)))
	}
}

func (w *window) press(id int) {
	switch {
	case id >= idRename && id < idRename+len(w.pcs):
		w.naming = w.pcs[id-idRename]
		w.show("name")
		return
	case id >= idTakeOff && id < idTakeOff+len(w.list):
		w.takeOff(w.list[id-idTakeOff])
		return
	case id >= idSide && id < idSide+maxPCs:
		w.open(w.pcs[id-idSide])
		return
	case id >= idForget && id < idForget+maxPCs:
		w.forget(w.pcs[id-idForget])
		return
	case id >= idSwitch && id < idSwitch+maxPCs:
		w.flip(w.pcs[id-idSwitch])
		return
	case id >= idCard && id < idCard+maxPCs:
		d := w.pcs[id-idCard]
		d.mu.Lock()
		stuck := d.stuck != ""
		d.mu.Unlock()
		if stuck {
			w.flip(d)
		} else {
			w.open(d)
		}
		return
	case id >= idFound && id < idFound+maxFound:
		if i := id - idFound; i < len(w.seen) {
			pSetWindowText.Call(w.kids[idAddr], u(w.seen[i].addr))
			pSetFocus.Call(w.kids[idPw])
		}
		return
	}
	switch id {
	case idHost, idAgain:
		if id == idAgain && isAdmin() {
			w.prepare(false)
			return
		}
		if _, err := asAdmin(w.hwnd, "--setup"); err != nil {
			if w.page == "wall" {
				return
			}
			w.msg = "Windows needs a Yes on its permission question before this PC can be controlled."
			w.show("trouble")
			return
		}
		if w.page != "wall" {
			w.away()
		}
	case idNap:
		w.nap(w.big)
	case idSend:
		w.release()
		if p := pickFiles(w.hwnd, "Send to "+w.big.label()+"'s desktop"); len(p) > 0 {
			w.big.add(sending(toDesktop, p))
		}
		pSetFocus.Call(w.hwnd)
	case idShareA, idShareB:
		w.pressShare(w.labels[id])
		pSetFocus.Call(w.hwnd)
	case idAsk:
		w.askThere()
	case idCancel:
		close(w.stop)
		w.stop = nil
		w.show("add")
	case idAllow, idDeny:
		question.Lock()
		// Clicks meant for whatever was underneath don't count, however many there are.
		if a := question.answer; a != nil && time.Since(question.shown) < time.Second {
			question.shown = time.Now()
		} else if a != nil && !question.shown.IsZero() {
			r := saidNo
			if id == idAllow {
				r = saidYes
			}
			select {
			case a <- r:
			default:
			}
		}
		question.Unlock()
	case idAllowed:
		if isAdmin() {
			w.showAllowed()
		} else if _, err := asAdmin(w.hwnd, "--allowed"); err == nil {
			w.away()
		}
	case idFreshPw:
		w.prepare(true)
	case idControl:
		w.msg = ""
		if len(w.pcs) == 0 {
			w.search()
			w.show("add")
		} else {
			w.show("wall")
		}
	case idAdd:
		if len(w.pcs) >= maxPCs {
			return
		}
		w.msg, w.editing, w.trying = "", nil, nil
		w.search()
		w.show("add")
	case idSearch:
		look.Lock()
		look.at = time.Time{}
		look.Unlock()
		w.search()
	case idSaveName, idOwnName:
		name := w.value(idNewName)
		if id == idOwnName {
			name = ""
		}
		w.naming.call(name)
		w.show("wall")
	case idBack:
		w.editing, w.trying = nil, nil
		if len(w.pcs) == 0 {
			w.show("home")
		} else {
			w.show("wall")
		}
	case idAll:
		w.show("wall")
	case idStart:
		w.setStart(!startsWithWindows())
	case idTray:
		w.tray.opts.Quits = !w.tray.opts.Quits
		w.tray.opts.save()
		w.tellOptions()
	case idFresh:
		w.tray.opts.Stays = !w.tray.opts.Stays
		w.tray.opts.save()
		w.tray.stays.Store(w.tray.opts.Stays)
		if !w.tray.opts.Stays && w.tray.updates != nil {
			w.tray.updates.hurry()
		}
		w.tellOptions()
	case idUpdate:
		w.labels[idUpdate] = "Updating"
		pInvalidate.Call(w.kids[idUpdate], 0, 0)
		w.tray.pressed.Store(true)
	case idQuit:
		w.tray.quit(true)
	case idDone:
		pDestroyWindow.Call(w.hwnd)
	case idRemove:
		if isAdmin() {
			w.msg = "Removing it from this PC"
			w.show("wait")
			go func() {
				err := remove()
				w.msg = "Removed. Nobody can connect to this PC any more."
				if err != nil {
					w.msg = "Part of it couldn't be removed: " + err.Error()
				}
				pPostMessage.Call(w.hwnd, 0x8002, 0, 0)
			}()
			return
		}
		if _, err := asAdmin(w.hwnd, "--remove"); err == nil {
			if w.tray != nil { // it may be the very file that's being removed
				w.tray.quit(false)
				return
			}
			pDestroyWindow.Call(w.hwnd)
		}
	case idConnect:
		w.connect()
	case idLeave:
		w.flip(w.big)
		w.show("wall")
	case idDark:
		if !w.big.flipScreen() {
			w.tooOld(w.big)
		}
		pSetFocus.Call(w.hwnd)
		w.tellControls()
	case idPad:
		w.askPads(w.big)
	case idSound:
		if !w.big.flipSound() {
			w.tooOld(w.big)
		}
		pSetFocus.Call(w.hwnd)
		w.tellControls()
	case idRestart, idPower:
		w.restart(w.big, id == idRestart)
	case idLock:
		w.big.send(cLock, nil)
		pSetFocus.Call(w.hwnd)
	case idCopy:
		w.big.mu.Lock()
		t := w.big.report(time.Now())
		w.big.mu.Unlock()
		if clipboard(w.hwnd, t) {
			w.copied = time.Now()
		}
		pSetFocus.Call(w.hwnd)
		pInvalidate.Call(w.hwnd, 0, 0)
	case idStop:
		for _, v := range everyone() {
			v.send(mStop)
		}
		time.Sleep(100 * time.Millisecond)
		for _, v := range everyone() {
			v.end()
		}
		lightsBack()
		switchOff()
	}
}

func (w *window) open(d *device) {
	w.release()
	d.mu.Lock()
	off := d.off
	d.mu.Unlock()
	if off {
		d.join()
	}
	w.big = d
	w.show("big")
	w.give(d, false)
}

func (w *window) flip(d *device) {
	d.mu.Lock()
	stuck, why, wake, off := d.stuck, d.why, d.canWake(), d.off
	d.mu.Unlock()
	if stuck == "" && wake && w.page == "wall" {
		d.wakeUp()
		return
	}
	if stuck != "" {
		w.editing, w.trying, w.msg = d, nil, why
		w.search()
		w.show("add")
		return
	}
	if off {
		d.join()
	} else {
		d.leave()
	}
	if w.page == "wall" {
		w.show("wall")
	}
}

func (w *window) forget(d *device) {
	if messageBox("Forget "+d.label()+"?\n\nTo add it again you'd need its password, or someone there to press Allow.", 0x40134) != 6 { // Yes, with No picked
		return
	}
	d.mu.Lock()
	d.closed = true
	resting.Delete(d.Addr)
	d.mu.Unlock()
	d.hangUp()
	for i, o := range w.pcs {
		if o == d {
			w.pcs = append(w.pcs[:i:i], w.pcs[i+1:]...)
			break
		}
	}
	save(w.pcs)
	if len(w.pcs) == 0 {
		w.show("home")
	} else {
		w.show("wall")
	}
}

func (w *window) connect() {
	addr, pw := strings.TrimSpace(w.value(idAddr)), strings.TrimSpace(w.value(idPw))
	if addr == "" || tidy(pw) == "" {
		w.msg = "Pick a PC or type its address, then type its password or press Ask to be allowed."
		pInvalidate.Call(w.hwnd, 0, 0)
		return
	}
	keep, _, _ := pSendMessage.Call(w.kids[idKeep], 0xF0, 0, 0)
	w.use(w.lookUp(addr), pw, keep == 1)
}

// lookUp turns a name on the list into its address.
func (w *window) lookUp(addr string) string {
	for _, f := range w.seen {
		if strings.EqualFold(f.name, addr) {
			return f.addr
		}
	}
	return addr
}

// askThere has the other PC show its Allow pop-up, and connects once someone presses it.
func (w *window) askThere() {
	addr := strings.TrimSpace(w.value(idAddr))
	if addr == "" {
		w.msg = "Pick a PC or type its address first."
		pInvalidate.Call(w.hwnd, 0, 0)
		return
	}
	addr = w.lookUp(addr)
	keep, _, _ := pSendMessage.Call(w.kids[idKeep], 0xF0, 0, 0)
	name := addr
	for _, f := range w.seen {
		if f.addr == addr && f.name != "" {
			name = f.name
		}
	}
	stop := make(chan struct{})
	w.asked, w.code, w.msg, w.stop = name, "", "", stop
	w.show("asking")
	tell := func(f func()) { // unless it was cancelled
		w.later(func() {
			if w.stop == stop {
				f()
			}
		})
	}
	go func() {
		key, err := askToAllow(addr, myName, func(code, name string) {
			tell(func() {
				w.code = code
				if name != "" {
					w.asked = name
				}
				pInvalidate.Call(w.hwnd, 0, 0)
			})
		}, stop)
		tell(func() {
			w.stop = nil
			if err != nil {
				w.msg = whyNot(err, w.asked)
				w.show("add")
				pSetWindowText.Call(w.kids[idAddr], u(addr))
				return
			}
			w.use(addr, key, keep == 1)
		})
	}()
}

// later runs f on the window's own thread.
func (w *window) later(f func()) {
	w.mu.Lock()
	w.todo = append(w.todo, f)
	w.mu.Unlock()
	pPostMessage.Call(w.hwnd, 0x8008, 0, 0)
}

func whyNot(err error, name string) string {
	var l errLater
	switch {
	case errors.Is(err, errNo):
		return "Someone pressed Don't allow on " + name + "."
	case errors.Is(err, errNobody):
		return "Nobody pressed Allow on " + name + " within five minutes. Ask again when someone's there."
	case errors.Is(err, errBusy):
		return "Another PC is already asking " + name + ". Answer that one first."
	case errors.Is(err, errFull):
		return name + " already allows 12 PCs. Remove one under Allowed PCs there first."
	case errors.Is(err, errOld):
		return name + " has an older version. Open Next Room " + version + " there first, or use its password."
	case errors.Is(err, errBroke):
		return name + " couldn't save it. Use its password for now."
	case errors.As(err, &l):
		return fmt.Sprintf("Someone just pressed Don't allow on %s. You can ask again in %d seconds.", name, l.secs)
	}
	return "Couldn't reach " + name + ". Check that it's on, then ask again."
}

// spaced makes the number easy to remember on the way to the other room.
func spaced(code string) string {
	if len(code) != 4 {
		return code
	}
	return code[:2] + " " + code[2:]
}

func (w *window) showAllowed() {
	l, err := allowedPCs()
	if w.list == nil { // the first time: from now on, keep it up to date
		go func() {
			for range time.Tick(time.Second) {
				pPostMessage.Call(w.hwnd, 0x8009, 0, 0)
			}
		}()
	}
	w.list, w.msg = append([]pass{}, l...), ""
	if err != nil {
		w.msg = "The list can't be read: " + err.Error()
	}
	w.show("allowed")
}

func (w *window) takeOff(p pass) {
	if messageBox("Stop "+p.Name+" from controlling this PC?\n\nIt's cut off straight away. It can still get in if it has the password.", 0x40134) != 6 {
		return
	}
	err := disallow(p.ID)
	w.showAllowed()
	if err != nil {
		w.msg = "Couldn't remove it: " + err.Error()
	}
}

// row is where one allowed PC goes: two columns, so twelve fit without scrolling.
func (w *window) row(i int) (x, y, wd int) {
	W, _ := w.size()
	s := w.s
	wd = (W - s(112)) / 2
	return s(48) + i%2*(wd+s(16)), s(104) + i/2*s(74), wd
}

// doing is what a PC's left button does. The caller holds the device's lock.
func (d *device) doing() string {
	switch {
	case d.stuck == "gone":
		return "Ask again"
	case d.stuck != "":
		return "New password"
	case d.canWake():
		return "Wake"
	case d.off:
		return "Connect"
	}
	return "Disconnect"
}

// use connects to a PC with its password, or with the key from an Allow.
func (w *window) use(addr, pw string, keep bool) {
	d := w.editing
	for _, o := range w.pcs {
		if d == nil && o.Addr == addr {
			d = o
		}
	}
	w.msg = ""
	if d != nil {
		d.set(func() { d.Addr, d.Password, d.stuck, d.off, d.why = addr, pw, "", false, "Connecting" })
		w.editing = d
		d.hangUp()
	} else {
		d = w.start(newDevice(addr, pw))
		d.Keep = keep
		w.pcs = append(w.pcs, d)
		w.trying, w.editing = d, nil
		go d.run()
	}
	w.open(d)
}

// start ties a device to this window.
func (w *window) start(d *device) *device {
	hwnd := w.hwnd
	d.redraw = func(d *device, r image.Rectangle) {
		w.mu.Lock()
		if old, ok := w.dirty[d]; ok && (old.Empty() || r.Empty()) {
			r = image.Rectangle{}
		} else if ok {
			r = r.Union(old)
		}
		w.dirty[d] = r
		post := !w.posted
		w.posted = true
		w.mu.Unlock()
		if post {
			pPostMessage.Call(hwnd, 0x8001, 0, 0)
		}
	}
	d.got = func(kind byte, b []byte) { w.received(d, kind, b) }
	d.changed = func() { pPostMessage.Call(hwnd, 0x8005, 0, 0) }
	return d
}

func (w *window) search() {
	if w.looking {
		return
	}
	w.looking = true
	pInvalidate.Call(w.hwnd, 0, 0)
	go func() {
		recent(5 * time.Second)
		pPostMessage.Call(w.hwnd, 0x8006, 0, 0)
	}()
}

// news refreshes just the parts of the window that changed.
func (w *window) news() {
	w.mu.Lock()
	list := w.dirty
	w.dirty, w.posted = map[*device]image.Rectangle{}, false
	w.mu.Unlock()
	for i, d := range w.pcs {
		r, ok := list[d]
		if !ok {
			continue
		}
		d.mu.Lock()
		stuck, why, live := d.stuck, d.why, d.live
		pw, ph := d.pic.w, d.pic.h
		ptr := w.pointerBox(d)
		d.mu.Unlock()
		if stuck != "" && (w.trying == d || w.editing == d) && w.page == "big" {
			w.msg = why + ". Check it and try again. Three wrong tries means a 30 second wait."
			if stuck == "gone" {
				w.msg = why + "."
			}
			if w.trying == d { // it never worked, so it isn't one of theirs yet
				d.mu.Lock()
				d.closed = true
				d.mu.Unlock()
				d.poke()
				w.pcs = append(w.pcs[:i:i], w.pcs[i+1:]...)
			}
			w.show("add")
			return
		}
		if live && (w.trying == d || w.editing == d) {
			w.trying, w.editing = nil, nil
		}
		switch {
		case w.page == "wall":
			pInvalidate.Call(w.kids[idCard+i], 0, 0)
			d.mu.Lock()
			busy := d.job != nil
			d.mu.Unlock()
			if r.Empty() || busy {
				d.mu.Lock()
				want := d.doing()
				d.mu.Unlock()
				if w.labels[idSwitch+i] != want {
					w.labels[idSwitch+i] = want
					pSetWindowText.Call(w.kids[idSwitch+i], u(want))
					pInvalidate.Call(w.kids[idSwitch+i], 0, 0)
				}
				x, y, cw, ch := w.card(i)
				b := rect{int32(x), int32(y + ch), int32(x + cw), int32(y + ch + w.s(54))}
				pInvalidate.Call(w.hwnd, uintptr(unsafe.Pointer(&b)), 0)
			}
		case w.page == "big" && w.big == d:
			w.tellShare()
			w.tellControls()
			if r.Empty() {
				pInvalidate.Call(w.hwnd, 0, 0)
				continue
			}
			W, _ := w.size()
			bar := rect{0, 0, int32(W), int32(w.s(barHeight))}
			pInvalidate.Call(w.hwnd, uintptr(unsafe.Pointer(&bar)), 0)
			x, y, wd, h := w.view(pw, ph)
			b := rect{int32(x + r.Min.X*wd/pw - 2), int32(y + r.Min.Y*h/ph - 2), int32(x + (r.Max.X*wd+pw-1)/pw + 2), int32(y + (r.Max.Y*h+ph-1)/ph + 2)}
			pInvalidate.Call(w.hwnd, uintptr(unsafe.Pointer(&b)), 0)
			if ptr != w.oldPtr {
				pInvalidate.Call(w.hwnd, uintptr(unsafe.Pointer(&w.oldPtr)), 0)
				pInvalidate.Call(w.hwnd, uintptr(unsafe.Pointer(&ptr)), 0)
				w.oldPtr = ptr
			}
		case w.page == "big":
			pInvalidate.Call(w.kids[idSide+i], 0, 0)
		}
	}
}

func (w *window) prepare(fresh bool) {
	w.msg = "Setting this PC up. This takes a few seconds."
	w.show("wait")
	go func() {
		pw, err := setUp(fresh)
		if err == nil {
			err = selfCheck()
		}
		w.pw, w.addrs = pw, addresses()
		for i := 0; i < 12 && len(w.addrs) == 0; i++ { // changing the wake setting can restart the network card
			time.Sleep(500 * time.Millisecond)
			w.addrs = addresses()
		}
		w.wakes = wakeLine(w.addrs)
		if len(w.addrs) == 0 {
			w.addrs = []string{"No network. Join Wi-Fi or plug in a cable."}
		}
		what := uintptr(1)
		if err != nil {
			w.msg, what = err.Error(), 2
		}
		pPostMessage.Call(w.hwnd, 0x8003, what, 0)
	}()
}

func (w *window) release() {
	for vk, k := range w.held {
		if w.big != nil {
			w.big.send(cKey, append(u16(vk, k[0]), byte(k[1]), 1))
		}
		delete(w.held, vk)
	}
}

func clipboard(hwnd uintptr, s string) bool {
	d, _ := syscall.UTF16FromString(s)
	if ok, _, _ := pOpenClipboard.Call(hwnd); ok == 0 {
		return false
	}
	defer pCloseClipboard.Call()
	pEmptyClipboard.Call()
	h, _, _ := pGlobalAlloc.Call(2, uintptr(len(d)*2))
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		return false
	}
	copy(unsafe.Slice((*uint16)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), len(d)), d)
	pGlobalUnlock.Call(h)
	r, _, _ := pSetClipboardData.Call(13, h)
	return r != 0
}

func isAdmin() bool { return windows.GetCurrentProcessToken().IsElevated() }

// away gets this window out of the way of the one that asks for permission.
func (w *window) away() {
	switch {
	case w.tray == nil:
		pDestroyWindow.Call(w.hwnd)
	case w.tray.opts.Quits:
		w.tray.quit(false)
	default:
		w.tray.hide()
	}
}

func (w *window) handle(msg uint32, wp, lp uintptr) (uintptr, bool) {
	if w.page == "tray" {
		if r, ok := w.tray.handle(msg, wp, lp); ok {
			return r, ok
		}
		if msg == 0x10 || msg == 0x02 {
			return 0, true
		}
	}
	inBig := w.page == "big" && w.big != nil
	switch msg {
	case 0x0F: // PAINT
		var ps paintStruct
		dc, _, _ := pBeginPaint.Call(w.hwnd, uintptr(unsafe.Pointer(&ps)))
		W, H := w.size()
		// Only the part that needs it gets a buffer, so a small change costs little.
		x, y := int(ps.Paint.L), int(ps.Paint.T)
		pw, ph := int(ps.Paint.R)-x, int(ps.Paint.B)-y
		if pw > 0 && ph > 0 {
			mem, _, _ := pCreateCompatibleDC.Call(dc)
			bmp, _, _ := pCompatibleBitmap.Call(dc, uintptr(pw), uintptr(ph))
			old, _, _ := pSelectObject.Call(mem, bmp)
			pSetViewportOrg.Call(mem, uintptr(-x), uintptr(-y), 0)
			w.paint(mem, W, H)
			pBitBlt.Call(dc, uintptr(x), uintptr(y), uintptr(pw), uintptr(ph), mem, uintptr(x), uintptr(y), 0x00CC0020)
			pSelectObject.Call(mem, old)
			pDeleteObject.Call(bmp)
			pDeleteDC.Call(mem)
		}
		pEndPaint.Call(w.hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0, true
	case 0x14: // ERASEBKGND
		return 1, true
	case 0x05: // SIZE
		if w.big != nil {
			w.big.view(wp != 1) // minimized: a mini picture is plenty
		}
		w.layout()
	case 0x2E0: // DPICHANGED
		w.dpi, w.fonts = int(wp&0xFFFF), map[[2]int]uintptr{}
		r := (*rect)(*(*unsafe.Pointer)(unsafe.Pointer(&lp)))
		pMoveWindow.Call(w.hwnd, uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), 1)
		return 0, true
	case 0x2B: // DRAWITEM
		w.drawButton((*drawItem)(*(*unsafe.Pointer)(unsafe.Pointer(&lp))))
		return 1, true
	case 0x138, 0x133: // CTLCOLORSTATIC, CTLCOLOREDIT
		pSetTextColor.Call(wp, ink)
		bg := white
		if w.page == "wall" {
			bg = blue
		}
		pSetBkColor.Call(wp, uintptr(bg))
		return brush(bg), true
	case 0x111: // COMMAND
		if wp>>16 == 0 {
			id := int(wp & 0xFFFF)
			if id == 1 && w.page == "add" { // Enter
				id = idConnect
			}
			if id == 1 && w.page == "name" {
				id = idSaveName
			}
			if id == 2 && w.page == "name" { // Escape
				id = idBack
			}
			if id >= idHost {
				w.press(id)
			}
			return 0, true
		}
	case 0x8001:
		w.news()
		return 0, true
	case 0x8002:
		pInvalidate.Call(w.hwnd, 0, 0)
		return 0, true
	case 0x8005: // a PC's name or address is new
		w.pcs = unique(w.pcs)
		if err := save(w.pcs); err != nil {
			messageBox("Your PCs couldn't be saved: "+err.Error(), 0x30)
		}
		if w.page == "wall" || w.page == "big" && !slices.Contains(w.pcs, w.big) {
			w.show("wall")
		} else {
			pInvalidate.Call(w.hwnd, 0, 0)
		}
		return 0, true
	case 0x8006:
		w.looking, w.seen = false, nil
		for _, f := range recent(time.Minute) {
			known := false
			for _, d := range w.pcs {
				known = known || d != w.editing && (f.id != "" && d.ID == f.id || f.id == "" && d.Addr == f.addr)
			}
			if !known && len(w.seen) < maxFound {
				w.seen = append(w.seen, f)
			}
		}
		if w.page == "add" {
			for i := 0; i < maxFound; i++ {
				if k := w.kids[idFound+i]; k != 0 {
					pDestroyWindow.Call(k)
					delete(w.kids, idFound+i)
				}
			}
			for i, f := range w.seen {
				w.button(idFound+i, f.name)
			}
			w.layout()
		}
		return 0, true
	case 0x20: // SETCURSOR: over the picture, show the pointer the other PC is showing
		if inBig && lp&0xFFFF == 1 && wp == w.hwnd {
			var p point
			pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
			pScreenToClient.Call(w.hwnd, uintptr(unsafe.Pointer(&p)))
			w.big.mu.Lock()
			x, y, wd, h := w.view(w.big.pic.w, w.big.pic.h)
			shape := int(w.big.shape)
			live := w.big.live && w.big.pic.px != nil
			w.big.mu.Unlock()
			if live && int(p.X) >= x && int(p.Y) >= y && int(p.X) < x+wd && int(p.Y) < y+h && shape > 0 && shape < len(pointerHandles) {
				pSetCursor.Call(pointerHandles[shape])
				return 1, true
			}
		}
	case 0x8003:
		if wp == 1 {
			w.show("ready")
		} else {
			w.show("trouble")
		}
		return 0, true
	case 0x8007: // the Allow pop-up, on or off
		question.Lock()
		on := question.answer != nil
		if on {
			question.shown = time.Now()
		}
		question.Unlock()
		if on {
			W, H := w.s(560), w.s(368)
			pSetWindowPos.Call(w.hwnd, ^uintptr(0), uintptr((metric(0)-W)/2), uintptr((metric(1)-H)/2), uintptr(W), uintptr(H), 0x50) // topmost, no activate, show
			w.layout()
		} else {
			pShowWindow.Call(w.hwnd, 0)
		}
		return 0, true
	case 0x8009:
		if w.page == "allowed" {
			if l, err := allowedPCs(); err == nil && !slices.EqualFunc(l, w.list, func(a, b pass) bool { return a.ID == b.ID }) {
				w.showAllowed()
			}
		}
		return 0, true
	case 0x8008:
		w.mu.Lock()
		fs := w.todo
		w.todo = nil
		w.mu.Unlock()
		for _, f := range fs {
			f()
		}
		return 0, true
	case 0x31D: // CLIPBOARDUPDATE
		if w.copiedThere != nil {
			w.copiedThere()
		}
		return 0, true
	case 0x233: // DROPFILES
		w.drop(wp)
		return 0, true
	case 0x07: // SETFOCUS
		if inBig {
			w.give(w.big, false)
		}
	case 0x8004: // pill on or off
		names, full := watchers()
		if names != "" {
			w.msg = names + " can see this PC"
			if full {
				w.msg = names + " is controlling this PC"
			}
			W := metric(0)
			pSetWindowPos.Call(w.hwnd, ^uintptr(0), uintptr((W-w.s(440))/2), 0, uintptr(w.s(440)), uintptr(w.s(38)), 0x50) // topmost, no activate, show
			w.layout()
		} else {
			pShowWindow.Call(w.hwnd, 0)
		}
		return 0, true
	case 0x100, 0x104, 0x101, 0x105: // keys
		if inBig {
			vk, sc, ext, up := int(wp), int(lp>>16&0xFF), int(lp>>24&1), int(msg&1)
			if vk == w.eaten { // the rest of a paste that's waiting for its files
				if up == 1 {
					w.eaten = 0
				}
				return 0, true
			}
			if up == 0 && w.pasting(vk) && w.give(w.big, true) {
				w.eaten = vk // it's pressed there once they've arrived
				return 0, true
			}
			if up == 0 && vk != 0x10 && vk != 0x11 {
				for _, m := range [][2]int{{0x10, 0x2A}, {0x11, 0x1D}} { // held since before this window had the keyboard
					if _, there := w.held[m[0]]; !there && pressed(m[0]) {
						w.held[m[0]] = [2]int{m[1], 0}
						w.big.send(cKey, append(u16(m[0], m[1]), 0, 0))
					}
				}
			}
			if up == 1 {
				delete(w.held, vk)
			} else {
				w.held[vk] = [2]int{sc, ext}
			}
			w.big.send(cKey, append(u16(vk, sc), byte(ext), byte(up)))
			return 0, true
		}
	case 0x102, 0x106:
		return 0, inBig
	case 0x08: // KILLFOCUS
		if inBig {
			w.release()
		}
	case 0x200, 0x201, 0x202, 0x204, 0x205, 0x207, 0x208, 0x203, 0x206, 0x209: // mouse
		if inBig {
			w.point(msg, int(int16(lp)), int(int16(lp>>16)))
			return 0, true
		}
	case 0x20A: // wheel
		if inBig {
			w.big.send(cWheel, u16(int(int16(wp>>16))))
			return 0, true
		}
	case 0x10: // CLOSE
		if w.page == "wait" && strings.HasPrefix(w.msg, "Setting") {
			return 0, true
		}
		if t := w.tray; t != nil && w == win && !t.leaving {
			if t.opts.Quits {
				t.quit(true)
			} else {
				t.hide()
			}
			return 0, true
		}
		w.release()
		time.Sleep(30 * time.Millisecond)
	case 0x24: // GETMINMAXINFO
		if w == win && w.page != "clip" {
			m := (*[5]point)(*(*unsafe.Pointer)(unsafe.Pointer(&lp)))
			m[3] = point{int32(w.s(1000)), int32(w.s(560))}
			return 0, true
		}
	case 0x02:
		pPostQuit.Call(0)
		return 0, true
	}
	return 0, false
}

func (w *window) point(msg uint32, x, y int) {
	d := w.big
	d.mu.Lock()
	vx, vy, vw, vh := w.view(d.pic.w, d.pic.h)
	ready := d.live && d.pic.px != nil && d.shown
	d.mu.Unlock()
	inside := x >= vx && y >= vy && x < vx+vw && y < vy+vh
	if !ready {
		return
	}
	act := map[uint32][2]byte{0x201: {0, 1}, 0x203: {0, 1}, 0x202: {0, 0}, 0x204: {1, 1}, 0x206: {1, 1}, 0x205: {1, 0}, 0x207: {2, 1}, 0x209: {2, 1}, 0x208: {2, 0}}
	a, click := act[msg]
	if !inside && !(click && a[1] == 0) {
		return
	}
	at := func(p, start, size int) int { return min(max((p-start)*65536/size+32768/size, 0), 65535) }
	w.big.send(cMove, u16(at(x, vx, vw), at(y, vy, vh)))
	if click {
		if a[1] == 1 {
			pSetFocus.Call(w.hwnd)
			pSetCapture.Call(w.hwnd)
		} else {
			pReleaseCapture.Call()
		}
		w.big.send(cButton, a[:])
	}
}

func proc(hwnd, msg, wp, lp uintptr) uintptr {
	for _, w := range []*window{win, pillWin, askWin, trayWin} {
		if w != nil && (w.hwnd == hwnd) {
			if r, ok := w.handle(uint32(msg), wp, lp); ok {
				return r
			}
		}
	}
	r, _, _ := pDefWindowProc.Call(hwnd, msg, wp, lp)
	return r
}

func makeWindow(title string, ex, style uintptr, wd, h int) *window {
	dpi := 96
	if pGetDpiForSystem.Find() == nil {
		d, _, _ := pGetDpiForSystem.Call()
		dpi = int(d)
	}
	cur, _, _ := pLoadCursor.Call(0, 32512)
	var inst windows.Handle
	windows.GetModuleHandleEx(0, nil, &inst)
	ico, _, _ := pLoadIcon.Call(uintptr(inst), 1)
	c := wndClass{Proc: syscall.NewCallback(proc), Inst: uintptr(inst), Cursor: cur, Icon: ico, Name: utf16("NextRoom")}
	c.Size = uint32(unsafe.Sizeof(c))
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&c)))
	w := &window{dpi: dpi, fonts: map[[2]int]uintptr{}, kids: map[int]uintptr{}, labels: map[int]string{}, held: map[int][2]int{}, dirty: map[*device]image.Rectangle{}}
	x, y := max((metric(0)-w.s(wd))/2, 0), max((metric(1)-w.s(h))/2, 0)
	w.hwnd, _, _ = pCreateWindowEx.Call(ex, u("NextRoom"), u(title), style|0x02000000, uintptr(x), uintptr(y), uintptr(w.s(wd)), uintptr(w.s(h)), 0, 0, uintptr(inst), 0)
	return w
}

func (w *window) loop() {
	var m message
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		if w.page != "big" {
			if ok, _, _ := pIsDialogMessage.Call(w.hwnd, uintptr(unsafe.Pointer(&m))); ok != 0 {
				continue
			}
		}
		pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func openApp(start string) {
	runtime.LockOSThread()
	loadPointers()
	if n, err := os.Hostname(); err == nil {
		myName = n
	}
	own := start != "--setup" && start != "--allowed" && start != "--remove"
	if own && !other() {
		return
	}
	win = makeWindow("Next Room", 0, 0x00CF0000, 1180, 780)
	switch start {
	case "--setup":
		win.prepare(false)
	case "--allowed":
		win.showAllowed()
	case "--remove":
		win.show("wait")
		win.press(idRemove)
	default:
		pDragAcceptFiles.Call(win.hwnd, 1)
		diskSpace = freeSpace
		go tidyUp(os.TempDir())
		win.readPads()
		win.hear()
		win.tray = startTray()
		trayWin = win.tray.w
		win.tray.keepUp()
		win.tray.parked = start == "--tray"
		win.tray.away.Store(start == "--tray")
		win.tray.stays.Store(win.tray.opts.Stays)
		if was := win.tray.opts.Ran; was != number(version) {
			win.tray.opts.Ran = number(version)
			win.tray.opts.save()
			if was != 0 && was < number(version) {
				win.tray.notify(1, "Next Room is up to date", "This PC now has version "+version+".")
			}
		}
		if extra == "" || updateFrom[:5] == "http:" {
			win.tray.startUpdates()
		}
		for _, d := range loadSaved() {
			win.pcs = append(win.pcs, win.start(d))
		}
		if len(win.pcs) > 0 {
			win.show("wall")
		} else {
			win.show("home")
		}
		for _, d := range win.pcs {
			go d.run()
		}
	}
	if start != "--tray" {
		pShowWindow.Call(win.hwnd, 5)
	}
	win.loop()
}

// unique drops a second entry for a PC that's already in the list, keeping the newer one.
func unique(ds []*device) []*device {
	last := map[string]*device{}
	for _, d := range ds {
		if d.ID != "" {
			if was := last[d.ID]; was != nil && d.Alias == "" {
				d.Alias = was.Alias // added again, so it keeps the name they gave it
			}
			last[d.ID] = d
		}
	}
	var out []*device
	for _, d := range ds {
		if d.ID != "" && last[d.ID] != d {
			d.mu.Lock()
			d.closed = true
			d.mu.Unlock()
			d.hangUp()
			continue
		}
		out = append(out, d)
	}
	return out
}

// pill is the orange bar at the top of the controlled PC, with its Stop button.
func pill() {
	runtime.LockOSThread()
	pillWin = makeWindow("Next Room bar", 0x08000088, 0x80000000, 440, 38) // topmost, tool window, no activate; popup
	pillWin.pilled = true
	pillWin.button(idStop, "Stop")
	askWin = makeWindow("Next Room question", 0x08000088, 0x80000000, 560, 368) // the same, so keys can't press it by accident
	askWin.page = "ask"
	askWin.button(idDeny, "Don't allow")
	askWin.button(idAllow, "Allow")
	showPill()
	pPostMessage.Call(askWin.hwnd, 0x8007, 0, 0) // in case someone asked already
	pillWin.loop()
}

func showPill() {
	if pillWin != nil {
		pPostMessage.Call(pillWin.hwnd, 0x8004, 0, 0)
	}
}

// tellShare brings the strip about files up to date.
func (w *window) tellShare() {
	if w.big == nil || w.page != "big" {
		return
	}
	n := &w.strip2
	had := *n
	w.big.mu.Lock()
	n.text, n.part, n.first, n.second = w.big.news(time.Now())
	w.big.mu.Unlock()
	if *n == had {
		return
	}
	w.labels[idShareA], w.labels[idShareB] = n.first, n.second
	if (had.text == "") != (n.text == "") || had.first != n.first || had.second != n.second {
		pSetWindowText.Call(w.kids[idShareA], u(n.first))
		pSetWindowText.Call(w.kids[idShareB], u(n.second))
		w.layout()
		pInvalidate.Call(w.kids[idShareA], 0, 0)
		pInvalidate.Call(w.kids[idShareB], 0, 0)
		return
	}
	W, H := w.size()
	r := rect{0, int32(H - w.foot()), int32(W), int32(H)}
	pInvalidate.Call(w.hwnd, uintptr(unsafe.Pointer(&r)), 0)
}

func (w *window) pressShare(label string) {
	d := w.big
	d.mu.Lock()
	j, o := d.job, d.offer
	switch label {
	case "Bring here", "Not now":
		d.offer = nil
	case "OK":
		d.job = nil
	}
	d.mu.Unlock()
	switch {
	case label == "Cancel" && j != nil:
		j.cancel()
	case label == "Bring here" && o != nil:
		w.bring(d, *o)
	case label == "Open folder" && j != nil && j.folder != "":
		openFolder(j.folder)
	}
	w.tellShare()
}

func pressed(vk int) bool { r, _, _ := pGetKeyState.Call(uintptr(vk)); return r&0x8000 != 0 }

// pasting is true for Ctrl+V and Shift+Insert.
func (w *window) pasting(vk int) bool {
	_, again := w.held[vk]
	ctrl, shift, alt := pressed(0x11), pressed(0x10), pressed(0x12)
	return !again && !alt && (vk == 'V' && ctrl && !shift || vk == 0x2D && shift && !ctrl)
}

// give makes sure that PC has what's on this clipboard. With press it's for a paste that's
// just been asked for, so files go too, and it says true if the paste has to wait for them.
func (w *window) give(d *device, press bool) (wait bool) {
	seq := clipSeq()
	d.mu.Lock()
	same := !d.share || !d.live || d.clipSeq == seq
	d.mu.Unlock()
	if same {
		return false
	}
	c, err := readClipboard(w.hwnd)
	if err != nil || (len(c.files) > 0 || c.secret) && !press {
		return false
	}
	known := func() { d.mu.Lock(); d.clipSeq = c.seq; d.mu.Unlock() }
	if len(c.files) > 0 {
		j := sending(toPaste, c.files)
		j.after = func(j *job, got arrived) {
			quick := time.Since(j.began) < 3*time.Second
			known()
			if !quick || got.left > 0 {
				return // by now something else may be in front there
			}
			j.pasted = true
			for _, k := range [][4]int{{0x11, 0x1D, 0, 0}, {'V', 0x2F, 0, 0}, {'V', 0x2F, 0, 1}, {0x11, 0x1D, 0, 1}} {
				d.send(cKey, append(u16(k[0], k[1]), byte(k[2]), byte(k[3])))
			}
		}
		w.release()
		d.add(j)
		return true
	}
	known()
	if len(c.clip) == 0 {
		return false
	}
	b, err := c.clip.pack()
	if err != nil {
		if press {
			j := &job{kind: toPaste, name: "that picture"}
			j.set(jobFailed, err)
			d.mu.Lock()
			d.job = j
			d.mu.Unlock()
			d.touch()
		}
		return false
	}
	d.send(cClip, b)
	return false
}

// received deals with what was copied on the PC being controlled.
func (w *window) received(d *device, kind byte, b []byte) {
	switch kind {
	case mWaker:
		if n, ok := readWaker(b); ok && n.Why != "" {
			w.later(func() { messageBox(d.label()+" couldn't go to sleep: "+n.Why, 0x40030) })
		}
	case mShare:
		w.later(func() {
			if w.big == d {
				w.give(d, false)
			}
		})
	case mClip:
		c, err := unpackClip(b)
		if err != nil || len(c) == 0 {
			return
		}
		w.later(func() {
			if w.big == d && writeClipboard(w.hwnd, c) == nil {
				d.mu.Lock()
				d.clipSeq, d.offer = clipSeq(), nil
				d.mu.Unlock()
			}
		})
	case mOffer:
		o, ok := readOffer(b)
		if !ok {
			return
		}
		w.later(func() {
			d.mu.Lock()
			old := d.job
			d.offer = &o
			d.mu.Unlock()
			if old != nil && old.kind == fromThere {
				old.cancel() // something newer was copied
			}
			if o.Size <= autoBring {
				w.bring(d, o)
			}
			w.tellShare()
		})
	}
}

func (w *window) bring(d *device, o offer) {
	d.mu.Lock()
	d.offer = nil
	d.mu.Unlock()
	j := bringing(o)
	j.after = func(j *job, got arrived) {
		j.folder = filepath.Dir(got.roots[0])
		w.later(func() {
			if writeFiles(w.hwnd, got.roots) == nil {
				d.mu.Lock()
				d.clipSeq = clipSeq()
				d.mu.Unlock()
			}
		})
	}
	d.add(j)
}

// drop sends dropped files to the PC whose picture they were dropped on.
func (w *window) drop(h uintptr) {
	paths := dropped(h)
	var p point
	pDragQueryPoint.Call(h, uintptr(unsafe.Pointer(&p)))
	pDragFinish.Call(h)
	in := func(id int) bool {
		var r rect
		if w.kids[id] == 0 {
			return false
		}
		pGetWindowRect.Call(w.kids[id], uintptr(unsafe.Pointer(&r)))
		o := point{}
		pClientToScreen.Call(w.hwnd, uintptr(unsafe.Pointer(&o)))
		x, y := p.X+o.X, p.Y+o.Y
		return x >= r.L && x < r.R && y >= r.T && y < r.B
	}
	d := w.big
	for i := range w.pcs {
		if in(idSide+i) || in(idCard+i) {
			d = w.pcs[i]
		}
	}
	if d == nil || len(paths) == 0 {
		return
	}
	d.mu.Lock()
	live := d.live
	d.mu.Unlock()
	if !live {
		messageBox(d.label()+" isn't connected right now, so nothing was sent.", 0x40030)
		return
	}
	d.add(sending(toDesktop, paths))
}

func (w *window) darkLabel() string {
	w.big.mu.Lock()
	defer w.big.mu.Unlock()
	if s := w.big.screen.State; w.big.live && (s == off || s == black) {
		return "Screen on"
	}
	return "Screen off"
}

func (w *window) soundLabel() string {
	w.big.mu.Lock()
	defer w.big.mu.Unlock()
	if w.big.Quiet {
		return "Unmute"
	}
	return "Mute"
}

// tellControls brings the buttons for that PC up to date.
func (w *window) tellControls() {
	for id, l := range map[int]string{idNap: w.napLabel(), idDark: w.darkLabel(), idSound: w.soundLabel()} {
		if l != w.labels[id] {
			w.labels[id] = l
			pSetWindowText.Call(w.kids[id], u(l))
			pInvalidate.Call(w.kids[id], 0, 0)
		}
	}
}

var pretendPads padReader // only when trying it out

// readPads passes this PC's controllers on to the PC in the big picture.
func (w *window) readPads() {
	from := pretendPads
	if from == nil {
		x := openXinput()
		if x == nil {
			return
		}
		from = x
	}
	p := &padDesk{from: from, who: func() (*device, bool) {
		front, _, _ := pForeground.Call()
		return w.bigNow.Load(), front == w.hwnd
	}, news: func(n int) {
		w.padsHere.Store(int32(n))
		pInvalidate.Call(w.hwnd, 0, 0)
	}}
	go p.run()
}

func (w *window) hear() {
	go (&ears{who: w.bigNow.Load, speak: playHere}).run()
}

func (w *window) askPads(d *device) {
	w.release()
	defer pSetFocus.Call(w.hwnd)
	d.mu.Lock()
	old := !d.live || d.pad.State == ""
	t, ask := d.padAsk(int(w.padsHere.Load()))
	d.mu.Unlock()
	switch {
	case old:
		w.tooOld(d)
	case !ask:
		messageBox(t, 0x40040)
	case messageBox(t, 0x40024) == 6: // Yes
		d.send(cPadSet, nil)
	}
}

func (w *window) tooOld(d *device) {
	d.mu.Lock()
	t, live := d.label()+" isn't connected right now.", d.live
	if live {
		t = "Open Next Room " + version + " on " + d.label() + " first. It has an older version."
	}
	d.mu.Unlock()
	messageBox(t, 0x40040)
}

// restart asks first, since work that isn't saved there could go.
func (w *window) restart(d *device, again bool) {
	w.release()
	defer pSetFocus.Call(w.hwnd)
	d.mu.Lock()
	can, n := d.live && d.screen.State != "", d.label()
	d.mu.Unlock()
	if !can {
		w.tooOld(d)
		return
	}
	t := "Shut down " + n + "?\n\nAnything that isn't saved there could be lost. To start it again, someone will probably have to press its power button."
	if again {
		t = "Restart " + n + "?\n\nAnything that isn't saved there could be lost. It connects again by itself once it's back."
	}
	if messageBox(t, 0x40124) == 6 { // Yes, with No picked
		d.restart(again)
	}
}

func (w *window) napLabel() string {
	w.big.mu.Lock()
	defer w.big.mu.Unlock()
	if w.big.live {
		return "Sleep"
	}
	return "Wake"
}

// nap puts the PC to sleep, or wakes it.
func (w *window) nap(d *device) {
	w.release()
	defer pSetFocus.Call(w.hwnd)
	d.mu.Lock()
	live, known := d.live, len(d.waker.Macs) > 0
	ask, can := d.sleepAsk()
	d.mu.Unlock()
	switch {
	case live && can:
		if messageBox(ask, 0x40124) == 6 { // Yes, with No picked
			d.rest()
		}
	case live:
		messageBox(ask, 0x40040)
	case known:
		d.wakeUp()
	default:
		messageBox(d.label()+" has to connect once with Next Room "+version+" on it before it can be woken from here.", 0x40040)
	}
}
