package main

import (
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Full screen: the other PC's picture covers the whole screen, and the keyboard and the mouse
// are for that PC alone, the Windows key and Alt+Tab included. Pushing the mouse against the
// top of the screen brings out a bar to leave with.

var (
	pSetHook         = user32.NewProc("SetWindowsHookExW")
	pUnhook          = user32.NewProc("UnhookWindowsHookEx")
	pNextHook        = user32.NewProc("CallNextHookEx")
	pPostThread      = user32.NewProc("PostThreadMessageW")
	pMonitorOf       = user32.NewProc("MonitorFromWindow")
	pMonitorInfo     = user32.NewProc("GetMonitorInfoW")
	pGetWindowLong   = user32.NewProc("GetWindowLongPtrW")
	pSetWindowLong   = user32.NewProc("SetWindowLongPtrW")
	pGetPlacement    = user32.NewProc("GetWindowPlacement")
	pSetPlacement    = user32.NewProc("SetWindowPlacement")
	pClipCursor      = user32.NewProc("ClipCursor")
	pGetClipCursor   = user32.NewProc("GetClipCursor")
	pStartTimer      = user32.NewProc("SetTimer")
	pStopTimer       = user32.NewProc("KillTimer")
	pGetAsyncKeyDown = user32.NewProc("GetAsyncKeyState")
)

const gwlStyle = ^uintptr(15) // -16

// keyInfo is what Windows tells about a key before anyone else hears of it.
type keyInfo struct {
	VK, Scan, Flags, Time uint32
	Extra                 uintptr
}

// grabber takes the keys while the picture covers the screen.
type grabber struct {
	hwnd      uintptr
	on        atomic.Bool // the PC is connected, so there's someone to give the keys to
	altTab    atomic.Bool // Alt+Tab stays with this PC
	fresh     atomic.Bool // forget which keys were down: some may have been let go unseen
	thread    uint32
	working   bool
	took      map[uint32]bool // down, and this PC wasn't told
	sent      map[uint32]bool // down on the other PC
	switching bool            // the Tab that's down is for this PC
	inFront   func() bool
	passItOn  func(vk, scan, ext int, up bool)
}

func (g *grabber) alt() bool { return g.sent[0xA4] || g.sent[0xA5] || g.sent[0x12] }

// key deals with one key and says whether to keep it from this PC.
func (g *grabber) key(k keyInfo) bool {
	if g.fresh.Swap(false) || g.took == nil {
		g.took, g.sent = map[uint32]bool{}, map[uint32]bool{}
	}
	vk, ext, up := k.VK, int(k.Flags&1), k.Flags&0x80 != 0
	mine := g.on.Load() && g.inFront()
	if up {
		took := g.took[vk]
		if g.sent[vk] || mine && !(vk == 0x09 && g.switching) {
			g.passItOn(plainKey(vk), int(k.Scan&0xFF), ext, true)
		}
		delete(g.took, vk)
		delete(g.sent, vk)
		if vk == 0x09 {
			g.switching = false
		}
		return took // one that went down here has to come up here
	}
	if !mine {
		return false
	}
	here := false
	if g.altTab.Load() {
		if vk == 0x09 && g.alt() {
			g.switching = true
			return false // the switcher here gets it, and the other PC hears nothing
		}
		switch vk { // Alt, and Shift for going backwards
		case 0x10, 0x12, 0xA0, 0xA1, 0xA4, 0xA5:
			here = true
		}
	}
	g.sent[vk] = true
	g.passItOn(plainKey(vk), int(k.Scan&0xFF), ext, false)
	if !here {
		g.took[vk] = true
	}
	return !here
}

// plainKey is the key as a window hears of it, with left and right the same.
func plainKey(vk uint32) int {
	switch vk {
	case 0xA0, 0xA1:
		return 0x10
	case 0xA2, 0xA3:
		return 0x11
	case 0xA4, 0xA5:
		return 0x12
	}
	return int(vk)
}

var (
	grab     *grabber
	hookProc = syscall.NewCallback(func(code, wp, lp uintptr) uintptr {
		if code == 0 && grab != nil && grab.key(*(*keyInfo)(*(*unsafe.Pointer)(unsafe.Pointer(&lp)))) {
			return 1
		}
		r, _, _ := pNextHook.Call(0, code, wp, lp)
		return r
	})
)

// start listens on a thread of its own, so a busy window never holds up the keyboard.
func (g *grabber) start() {
	ready := make(chan bool)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var m message
		pPeekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 0)
		g.thread = windows.GetCurrentThreadId()
		var inst windows.Handle
		windows.GetModuleHandleEx(0, nil, &inst)
		h, _, _ := pSetHook.Call(13, hookProc, uintptr(inst), 0) // every key, first
		ready <- h != 0
		if h == 0 {
			return
		}
		for {
			if r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) <= 0 {
				break
			}
		}
		pUnhook.Call(h)
	}()
	g.working = <-ready
}

func (g *grabber) stop() {
	g.on.Store(false)
	if g.working {
		pPostThread.Call(uintptr(g.thread), 0x12, 0, 0)
		g.working = false
	}
}

// grabbing is whether the keys come from there instead of the usual way.
func (w *window) grabbing() bool { return w.full && grab != nil && grab.working && grab.on.Load() }

// down is whether a key like Ctrl is held.
func (w *window) down(vk int) bool {
	if w.grabbing() {
		_, held := w.held[vk]
		return held
	}
	return pressed(vk)
}

func b2p(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// screen is the whole of the screen this window is on.
func (w *window) screen() rect {
	m, _, _ := pMonitorOf.Call(w.hwnd, 2)
	var i struct {
		Size       uint32
		Whole, Use rect
		Flags      uint32
	}
	i.Size = uint32(unsafe.Sizeof(i))
	if r, _, _ := pMonitorInfo.Call(m, uintptr(unsafe.Pointer(&i))); r == 0 {
		return rect{0, 0, int32(metric(0)), int32(metric(1))}
	}
	return i.Whole
}

func (w *window) cover() {
	r := w.screen()
	pSetWindowPos.Call(w.hwnd, 0, uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), 0x60) // on top, frame changed, show
}

func (w *window) setFull(on bool) {
	if !on {
		w.unfull()
		w.show("big")
		return
	}
	if w.full || w.big == nil {
		return
	}
	w.release()
	w.placed[0] = uint32(unsafe.Sizeof(w.placed))
	pGetPlacement.Call(w.hwnd, uintptr(unsafe.Pointer(&w.placed)))
	w.full, w.bar, w.barAt = true, true, time.Now().Add(3*time.Second) // long enough to read how to leave
	style, _, _ := pGetWindowLong.Call(w.hwnd, gwlStyle)
	pSetWindowLong.Call(w.hwnd, gwlStyle, style&^0x00CF0000|0x80000000)
	w.show("big")
	w.cover()
	grab = &grabber{hwnd: w.hwnd,
		inFront: func() bool { f, _, _ := pForeground.Call(); return f == w.hwnd },
		passItOn: func(vk, scan, ext int, up bool) {
			pPostMessage.Call(w.hwnd, 0x800A, uintptr(vk), uintptr(scan)|uintptr(ext)<<8|b2p(up)<<9)
		},
	}
	grab.altTab.Store(w.altTab())
	grab.start()
	pStartTimer.Call(w.hwnd, 7, 100, 0)
	w.watchFull()
}

// unfull gives the window its edges back.
func (w *window) unfull() {
	if !w.full {
		return
	}
	pStopTimer.Call(w.hwnd, 7)
	grab.stop()
	w.release()
	w.full = false
	w.fence(false)
	style, _, _ := pGetWindowLong.Call(w.hwnd, gwlStyle)
	pSetWindowLong.Call(w.hwnd, gwlStyle, style&^0x80000000|0x00CF0000)
	pSetPlacement.Call(w.hwnd, uintptr(unsafe.Pointer(&w.placed)))
	pSetWindowPos.Call(w.hwnd, 0, 0, 0, 0, 0, 0x27) // frame changed, same place, size and order
}

func (w *window) altTab() bool { return w.tray != nil && w.tray.opts.AltTab }

func (w *window) flipAltTab() {
	if w.tray != nil {
		w.tray.opts.AltTab = !w.tray.opts.AltTab
		w.tray.opts.save()
		grab.altTab.Store(w.tray.opts.AltTab)
	}
	w.labels[idAltTab] = w.altTabLabel()
	pSetWindowText.Call(w.kids[idAltTab], u(w.labels[idAltTab]))
	pInvalidate.Call(w.kids[idAltTab], 0, 0)
	w.watchFull()
}

func (w *window) altTabLabel() string {
	if w.altTab() {
		return "Alt+Tab here: on"
	}
	return "Alt+Tab here: off"
}

// fence keeps the mouse on this screen, so a click on another one can't take the keyboard away.
func (w *window) fence(on bool) {
	if !on {
		if w.fenced {
			pClipCursor.Call(0)
			w.fenced = false
		}
		return
	}
	var now rect
	pGetClipCursor.Call(uintptr(unsafe.Pointer(&now)))
	if r := w.screen(); now != r {
		pClipCursor.Call(uintptr(unsafe.Pointer(&r)))
	}
	w.fenced = true
}

// barRect is where the bar for leaving goes.
func (w *window) barRect() rect {
	W, _ := w.size()
	wd := min(w.s(760), W)
	return rect{int32((W - wd) / 2), 0, int32((W + wd) / 2), int32(w.s(50))}
}

// watchFull looks ten times a second: is the mouse asking for the bar, and who gets the keys?
func (w *window) watchFull() {
	if !w.full || w.big == nil {
		return
	}
	w.big.mu.Lock()
	live := w.big.live
	w.big.mu.Unlock()
	f, _, _ := pForeground.Call()
	front := f == w.hwnd
	if grab.on.Load() != live {
		w.release()
		grab.fresh.Store(true)
		grab.on.Store(live)
	}
	w.fence(front && live && !w.altTab())
	var p point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	busy := false
	for _, b := range []uintptr{1, 2, 4} { // dragging something there
		r, _, _ := pGetAsyncKeyDown.Call(b)
		busy = busy || r&0x8000 != 0
	}
	sc := w.screen()
	var at rect
	pGetWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&at)))
	if front && at != sc {
		w.cover()
	}
	top := front && p.Y <= sc.T && p.X >= sc.L && p.X < sc.R
	pScreenToClient.Call(w.hwnd, uintptr(unsafe.Pointer(&p)))
	w.moveBar(barStep(w.bar, top, inside(w.barRect(), p, w.s(16)), busy, live, &w.barAt, time.Now()))
}

func inside(r rect, p point, near int) bool {
	n := int32(near)
	return p.X >= r.L-n && p.X < r.R+n && p.Y >= r.T-n && p.Y < r.B+n
}

// barStep says whether the bar should be out. at is since when the mouse has been at the top
// while it's away, and until when it stays while it's out.
func barStep(out, top, over, busy, live bool, at *time.Time, now time.Time) bool {
	if out {
		if top || over || !live {
			if t := now.Add(700 * time.Millisecond); t.After(*at) {
				*at = t
			}
		}
		if now.Before(*at) {
			return true
		}
		*at = time.Time{}
		return false
	}
	switch {
	case !live:
	case !top || busy:
		*at = time.Time{}
		return false
	case at.IsZero():
		*at = now
		return false
	case now.Sub(*at) < 300*time.Millisecond:
		return false
	}
	*at = now.Add(700 * time.Millisecond)
	return true
}

func (w *window) moveBar(out bool) {
	if out == w.bar {
		return
	}
	w.bar = out
	w.layout()
}

func (w *window) putBar() {
	r := w.barRect()
	x, y, wd, h := int(r.L), int(r.T), int(r.R-r.L), int(r.B-r.T)
	leave, alt := w.s(180), w.s(180)
	w.put(idFullName, x, y, wd-leave-alt, h)
	w.put(idAltTab, x+wd-leave-alt, y, alt, h)
	w.put(idUnfull, x+wd-leave, y, leave, h)
	for _, id := range []int{idFullName, idAltTab, idUnfull} {
		pShowWindow.Call(w.kids[id], 8*b2p(w.bar)) // show without taking the keyboard, or hide
	}
}

func (w *window) drawFullName(it *drawItem) {
	W, H := int(it.Rc.R), int(it.Rc.B)
	fill(it.DC, 0, 0, W, H, blue)
	name, line := "", ""
	if d := w.big; d != nil {
		d.mu.Lock()
		name = d.label()
		if !d.live {
			line = d.why
			if line == "" {
				line = "Connecting"
			}
		}
		d.mu.Unlock()
	}
	if line == "" {
		line = "Push the mouse up here to see this again"
	}
	w.text(it.DC, name, w.s(16), w.s(4), W-w.s(28), 16, 700, ink, 0x8020)
	w.text(it.DC, line, w.s(16), w.s(26), W-w.s(28), 13, 400, ink, 0x8020)
}
