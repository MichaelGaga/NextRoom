package main

import (
	"path/filepath"
	"time"
	"unsafe"
)

const (
	noticeHigh = 30
	lineWide   = 64
	lineHigh   = 8
)

func noticeFile() string { return filepath.Join(secretDir(), "notice.json") }

// noticeSize is for the whole bar or for the line it shrinks to.
func (w *window) noticeSize() (wd, h int) {
	if !w.note.out {
		if w.note.Side != 0 {
			return w.s(lineHigh), w.s(lineWide)
		}
		return w.s(lineWide), w.s(lineHigh)
	}
	dc, _, _ := pGetDC.Call(w.hwnd)
	defer pReleaseDC.Call(w.hwnd, dc)
	pSelectObject.Call(dc, w.font(14, 700))
	var r rect
	pDrawText.Call(dc, u(w.msg), ^uintptr(0), uintptr(unsafe.Pointer(&r)), 0xC20) // one line, only measure
	return min(int(r.R)+w.s(26+14+64+4), metric(0)), w.s(noticeHigh)
}

func (w *window) putNotice() {
	wd, h := w.noticeSize()
	x, y := w.note.place(metric(0), metric(1), wd, h)
	pShowWindow.Call(w.kids[idStop], 8*b2p(w.note.out))
	pSetWindowPos.Call(w.hwnd, ^uintptr(0), uintptr(x), uintptr(y), uintptr(wd), uintptr(h), 0x50) // topmost, no activate, show
	w.layout()
}

func (w *window) tellNotice() {
	names, full := watchers()
	w.msg = ""
	if names != "" {
		w.msg = names + " can see this PC"
		if full {
			w.msg = names + " is controlling this PC"
		}
	}
	if !w.note.say(w.msg) {
		return
	}
	if w.msg == "" {
		pStopTimer.Call(w.hwnd, 8)
		pShowWindow.Call(w.hwnd, 0)
		return
	}
	pStartTimer.Call(w.hwnd, 8, 100, 0)
	w.putNotice()
}

// handleNotice is for the bar's own window: watching the mouse and being dragged.
func (w *window) handleNotice(msg uint32, wp uintptr) bool {
	var p point
	var r rect
	switch msg {
	case 0x113, 0x200, 0x201, 0x202:
		pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
		pGetWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	}
	switch msg {
	case 0x8004:
		w.tellNotice()
	case 0x7E: // DISPLAYCHANGE
		if w.msg != "" {
			w.putNotice()
		}
	case 0x20: // SETCURSOR: it can be moved
		if wp != w.hwnd || !w.note.out {
			return false
		}
		c, _, _ := pLoadCursor.Call(0, 32646)
		pSetCursor.Call(c)
	case 0x113: // TIMER
		b, _, _ := pGetAsyncKeyDown.Call(1)
		held := b&0x8000 != 0
		if w.dragging && !held {
			w.letGo()
		}
		w.pull(p, r)
		if w.note.step(inside(r, p, 0) || w.dragging, held, time.Now()) {
			w.putNotice()
		}
	case 0x201: // LBUTTONDOWN
		if w.note.out {
			w.dragging, w.dragAt = true, int(p.X-r.L)
			pSetCapture.Call(w.hwnd)
			pStartTimer.Call(w.hwnd, 8, 15, 0)
		}
	case 0x200: // MOUSEMOVE
		w.pull(p, r)
	case 0x202: // LBUTTONUP
		if w.dragging {
			w.pull(p, r)
			w.letGo()
		}
	default:
		return false
	}
	return true
}

func (w *window) pull(p point, r rect) {
	if was := w.note; w.dragging {
		if w.note.dock(metric(0), metric(1), int(r.R-r.L), int(p.X), int(p.Y), w.dragAt); w.note != was {
			w.putNotice()
		}
	}
}

// Dock to the edge nearest the pointer. Keep the expanded text horizontal.
func (n *notice) dock(W, H, width, x, y, grab int) {
	if min(x, W-1-x) >= min(y, H-1-y) {
		n.drag(W, H, width, x-grab, y)
		return
	}
	n.Side = -1
	if x >= W/2 {
		n.Side = 1
	}
	n.Along = min(max(y*1000/max(H, 1), 0), 1000)
}

func (w *window) letGo() {
	w.dragging = false
	pReleaseCapture.Call()
	pStartTimer.Call(w.hwnd, 8, 100, 0)
	w.note.save()
}
