package main

import (
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	wtsapi   = windows.NewLazySystemDLL("wtsapi32.dll")

	pOpenWindowStation  = user32.NewProc("OpenWindowStationW")
	pSetWindowStation   = user32.NewProc("SetProcessWindowStation")
	pGetThreadDesktop   = user32.NewProc("GetThreadDesktop")
	pOpenInputDesktop   = user32.NewProc("OpenInputDesktop")
	pSetThreadDesktop   = user32.NewProc("SetThreadDesktop")
	pCloseDesktop       = user32.NewProc("CloseDesktop")
	pGetUserObjectInfo  = user32.NewProc("GetUserObjectInformationW")
	pGetDC              = user32.NewProc("GetDC")
	pReleaseDC          = user32.NewProc("ReleaseDC")
	pGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	pSendInput          = user32.NewProc("SendInput")
	pGetCursorPos       = user32.NewProc("GetCursorPos")
	pGetCursorInfo      = user32.NewProc("GetCursorInfo")
	pDrawIconEx         = user32.NewProc("DrawIconEx")
	pLockWorkStation    = user32.NewProc("LockWorkStation")
	pSetDpiCtx          = user32.NewProc("SetProcessDpiAwarenessContext")
	pMessageBox         = user32.NewProc("MessageBoxW")
	pCreateCompatibleDC = gdi32.NewProc("CreateCompatibleDC")
	pCreateDIBSection   = gdi32.NewProc("CreateDIBSection")
	pSelectObject       = gdi32.NewProc("SelectObject")
	pDeleteObject       = gdi32.NewProc("DeleteObject")
	pDeleteDC           = gdi32.NewProc("DeleteDC")
	pBitBlt             = gdi32.NewProc("BitBlt")
	pGdiFlush           = gdi32.NewProc("GdiFlush")
	pSetExecState       = kernel32.NewProc("SetThreadExecutionState")
	pShellExecuteEx     = shell32.NewProc("ShellExecuteExW")
	pQuerySession       = wtsapi.NewProc("WTSQuerySessionInformationW")
	pFreeMemory         = wtsapi.NewProc("WTSFreeMemory")
)

type point struct{ X, Y int32 }
type rect struct{ L, T, R, B int32 }

type bitmapInfo struct {
	Size                   uint32
	Width, Height          int32
	Planes, Bits           uint16
	Compression, SizeImage uint32
	XPels, YPels           int32
	Used, Important        uint32
	Colors                 [1]uint32
}

func dib(w, h int) bitmapInfo {
	return bitmapInfo{Size: 40, Width: int32(w), Height: -int32(h), Planes: 1, Bits: 32}
}

func u(s string) uintptr { return uintptr(unsafe.Pointer(utf16(s))) }
func utf16(s string) *uint16 {
	p, err := windows.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", ""))
	if err != nil {
		panic(err)
	}
	return p
}
func metric(i int) int { r, _, _ := pGetSystemMetrics.Call(uintptr(i)); return int(int32(r)) }

// desk keeps the calling thread on whichever desktop Windows is showing: the normal
// one, or the separate one it uses for the lock screen and permission questions.
type desk struct {
	h    uintptr
	name string
}

func deskName(h uintptr) string {
	var name [64]uint16
	var n uint32
	pGetUserObjectInfo.Call(h, 2, uintptr(unsafe.Pointer(&name[0])), 128, uintptr(unsafe.Pointer(&n)))
	return windows.UTF16ToString(name[:])
}

func (d *desk) follow() error {
	h, _, e := pOpenInputDesktop.Call(0, 0, 0x10000000) // GENERIC_ALL
	if h == 0 {
		return fmt.Errorf("open desktop: %w", e)
	}
	got := deskName(h)
	on := d.name
	if d.h == 0 { // not moved yet, so this thread is wherever it was born
		t, _, _ := pGetThreadDesktop.Call(uintptr(windows.GetCurrentThreadId()))
		on = deskName(t)
	}
	if got == on {
		d.name = got
		pCloseDesktop.Call(h)
		return nil
	}
	if ok, _, e := pSetThreadDesktop.Call(h); ok == 0 {
		pCloseDesktop.Call(h)
		return fmt.Errorf("switch to %s: %w", got, e)
	}
	if d.h != 0 {
		pCloseDesktop.Call(d.h)
	}
	d.h, d.name = h, got
	return nil
}

type cursorInfo struct {
	Size, Flags uint32
	Cursor      uintptr
	Pos         point
}

type camera struct {
	w, h int
	dc   uintptr
	bmp  uintptr
	old  uintptr
	px   []byte
}

func (c *camera) close() {
	if c.dc != 0 {
		pSelectObject.Call(c.dc, c.old)
		pDeleteObject.Call(c.bmp)
		pDeleteDC.Call(c.dc)
	}
	*c = camera{}
}

func (c *camera) shoot() error {
	w, h := metric(0), metric(1)
	if w <= 0 || h <= 0 {
		return fmt.Errorf("no screen")
	}
	scr, _, e := pGetDC.Call(0)
	if scr == 0 {
		return fmt.Errorf("screen: %w", e)
	}
	defer pReleaseDC.Call(0, scr)
	if c.dc == 0 || c.w != w || c.h != h {
		c.close()
		dc, _, _ := pCreateCompatibleDC.Call(scr)
		bi := dib(w, h)
		var bits unsafe.Pointer
		b, _, e := pCreateDIBSection.Call(dc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
		if b == 0 {
			pDeleteDC.Call(dc)
			return fmt.Errorf("picture: %w", e)
		}
		c.old, _, _ = pSelectObject.Call(dc, b)
		c.w, c.h, c.dc, c.bmp = w, h, dc, b
		c.px = unsafe.Slice((*byte)(bits), w*h*4)
	}
	if ok, _, e := pBitBlt.Call(c.dc, 0, 0, uintptr(w), uintptr(h), scr, 0, 0, 0x00CC0020); ok == 0 {
		return fmt.Errorf("copy screen: %w", e)
	}
	pGdiFlush.Call()
	return nil
}

// input is the Windows INPUT structure; mouse and keyboard share the space after kind.
type input struct {
	kind uint32
	_    uint32
	data [32]byte
}

func inject(in input) error {
	n, _, e := pSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if n != 1 {
		return fmt.Errorf("Windows refused the input: %w", e)
	}
	return nil
}

func mouse(x, y int, data int32, flags uint32) error {
	in := input{}
	p := (*struct {
		X, Y  int32
		Data  int32
		Flags uint32
	})(unsafe.Pointer(&in.data[0]))
	p.X, p.Y, p.Data, p.Flags = int32(x), int32(y), data, flags
	return inject(in)
}

func keyboard(vk, scan int, ext, up bool) error {
	in := input{kind: 1}
	p := (*struct {
		Vk, Scan uint16
		Flags    uint32
	})(unsafe.Pointer(&in.data[0]))
	p.Vk, p.Scan = uint16(vk), uint16(scan)
	if ext {
		p.Flags |= 1
	}
	if up {
		p.Flags |= 2
	}
	return inject(in)
}

// locked asks Windows whether the session is locked: 1 yes, 0 no, 2 it won't say.
func locked(session uint32) byte {
	var buf unsafe.Pointer
	var n uint32
	if ok, _, _ := pQuerySession.Call(0, uintptr(session), 25, uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n))); ok == 0 || buf == nil {
		return 2
	}
	defer pFreeMemory.Call(uintptr(buf))
	if n < 20 {
		return 2
	}
	b := unsafe.Slice((*uint32)(buf), 5) // Level, padding, SessionId, SessionState, SessionFlags
	switch b[4] {
	case 0:
		return 1
	case 1:
		return 0
	}
	return 2
}

// asUser starts this program again as the person signed in at the screen.
func asUser(session uint32, exe, args string) (windows.Handle, error) {
	var tok windows.Token
	if err := windows.WTSQueryUserToken(session, &tok); err != nil {
		return 0, fmt.Errorf("nobody is signed in: %w", err)
	}
	defer tok.Close()
	return launch(tok, exe, args)
}

func launch(tok windows.Token, exe, args string) (windows.Handle, error) {
	return launchWith(tok, exe, args, 0, 0)
}

type shellExecuteInfo struct {
	Size, Mask              uint32
	Hwnd                    uintptr
	Verb, File, Params, Dir *uint16
	Show                    int32
	Inst                    uintptr
	IDList                  uintptr
	Class                   *uint16
	ClassKey                uintptr
	HotKey                  uint32
	Icon                    uintptr
	Process                 windows.Handle
}

// asAdmin makes Windows ask its permission question, then runs this program with args.
func asAdmin(hwnd uintptr, args string) (windows.Handle, error) {
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	si := shellExecuteInfo{Mask: 0x40 | 0x100, Hwnd: hwnd, Verb: utf16("runas"), File: utf16(exe), Params: utf16(args), Show: 1}
	si.Size = uint32(unsafe.Sizeof(si))
	if ok, _, e := pShellExecuteEx.Call(uintptr(unsafe.Pointer(&si))); ok == 0 {
		return 0, e
	}
	return si.Process, nil
}

func messageBox(text string, flags uint32) int {
	r, _, _ := pMessageBox.Call(0, u(text), u("Next Room"), uintptr(flags))
	return int(r)
}

// atScreen moves this process to the station that owns the real screen. It has to come
// before anything else touches a window.
func atScreen() {
	h, _, e := pOpenWindowStation.Call(u("winsta0"), 0, 0x2000000) // MAXIMUM_ALLOWED
	if h == 0 {
		logf("station: %v", e)
		return
	}
	if ok, _, e := pSetWindowStation.Call(h); ok == 0 {
		logf("station: %v", e)
	}
}

// The pointers Windows comes with, in the order their numbers travel.
var pointers = []uintptr{0, 32512, 32513, 32649, 32514, 32650, 32515, 32642, 32643, 32644, 32645, 32646, 32648}
var pointerHandles []uintptr

func loadPointers() {
	for _, id := range pointers {
		h := uintptr(0)
		if id != 0 {
			h, _, _ = pLoadCursor.Call(0, id)
		}
		pointerHandles = append(pointerHandles, h)
	}
}

func (s *screen) pointer() (byte, int, int) {
	ci := cursorInfo{}
	ci.Size = uint32(unsafe.Sizeof(ci))
	if ok, _, _ := pGetCursorInfo.Call(uintptr(unsafe.Pointer(&ci))); ok == 0 {
		return 1, 0, 0
	}
	shape := byte(1)
	for i, h := range pointerHandles {
		if i > 0 && h == ci.Cursor {
			shape = byte(i)
		}
	}
	at := func(v int32, size int) int { return min(max((int(v)*65536+32768)/max(size, 1), 0), 65535) }
	return shape, at(ci.Pos.X, metric(0)), at(ci.Pos.Y, metric(1))
}
