package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Turning this PC's screen off takes two things. A black cover goes over everything at once:
// Windows shows it on the screen but leaves it out of any copy of the screen, and clicks go
// through it. Then the monitor is told over its cable to switch off, where it takes orders.
// Windows' own way of switching screens off is no use, since any click turns them on again.

var (
	dxva2             = windows.NewLazySystemDLL("dxva2.dll")
	pMonitorCount     = dxva2.NewProc("GetNumberOfPhysicalMonitorsFromHMONITOR")
	pMonitorList      = dxva2.NewProc("GetPhysicalMonitorsFromHMONITOR")
	pMonitorAsk       = dxva2.NewProc("GetVCPFeatureAndVCPFeatureReply")
	pMonitorTell      = dxva2.NewProc("SetVCPFeature")
	pMonitorFree      = dxva2.NewProc("DestroyPhysicalMonitor")
	pEnumMonitors     = user32.NewProc("EnumDisplayMonitors")
	pSetAffinity      = user32.NewProc("SetWindowDisplayAffinity")
	pGetAffinity      = user32.NewProc("GetWindowDisplayAffinity")
	pSetLayered       = user32.NewProc("SetLayeredWindowAttributes")
	pRegisterRaw      = user32.NewProc("RegisterRawInputDevices")
	pGetRaw           = user32.NewProc("GetRawInputData")
	pPeekMessage      = user32.NewProc("PeekMessageW")
	pGetStockObject   = gdi32.NewProc("GetStockObject")
	pInitiateShutdown = windows.NewLazySystemDLL("advapi32.dll").NewProc("InitiateSystemShutdownExW")
)

// ddc is a monitor that takes orders over its cable.
type ddc struct{ h uintptr }

const powerCode = 0xD6

func (d ddc) power() (int, error) {
	var kind, now, most uint32
	if ok, _, e := pMonitorAsk.Call(d.h, powerCode, uintptr(unsafe.Pointer(&kind)), uintptr(unsafe.Pointer(&now)), uintptr(unsafe.Pointer(&most))); ok == 0 {
		return 0, e
	}
	if now&0xFF == 0 {
		return 0, errors.New("no answer")
	}
	return int(now & 0xFF), nil
}
func (d ddc) set(v int) error {
	if ok, _, e := pMonitorTell.Call(d.h, powerCode, uintptr(v)); ok == 0 {
		return e
	}
	return nil
}
func (d ddc) free() { pMonitorFree.Call(d.h) }

var enumMonitors struct {
	fn  uintptr
	got []uintptr
}

func screens() []uintptr {
	if enumMonitors.fn == 0 {
		enumMonitors.fn = syscall.NewCallback(func(m, dc, r, p uintptr) uintptr {
			enumMonitors.got = append(enumMonitors.got, m)
			return 1
		})
	}
	enumMonitors.got = nil
	pEnumMonitors.Call(0, 0, enumMonitors.fn, 0)
	return enumMonitors.got
}

func realMonitors() (out []monitor) {
	if pMonitorList.Find() != nil {
		return nil
	}
	for _, m := range screens() {
		var n uint32
		if ok, _, _ := pMonitorCount.Call(m, uintptr(unsafe.Pointer(&n))); ok == 0 || n == 0 || n > 16 {
			continue
		}
		type physical struct {
			H    uintptr
			Name [128]uint16
		}
		list := make([]physical, n)
		if ok, _, _ := pMonitorList.Call(m, uintptr(n), uintptr(unsafe.Pointer(&list[0]))); ok == 0 {
			continue
		}
		for _, p := range list {
			out = append(out, ddc{p.H})
		}
	}
	return out
}

func screenCount() int { return len(screens()) }

var (
	room       *darkRoom
	hidden     *cover
	loses      bool // switching the monitor off makes Windows lose it, so it only goes black
	trustCover bool // tests only: the stand-in for Windows can't leave a window out of a copy
	monitorsOf = realMonitors
)

func init() { room = newDarkRoom(goDark, func(s screenState) { tellScreen(everyone(), s) }) }

func tellScreen(vs []*visit, s screenState) {
	for _, v := range vs {
		v.send(mScreen, s.bytes())
	}
}

// darkMark is there while the monitors are off, so they come back on even if this app is
// stopped halfway.
func darkMark() string { return filepath.Join(secretDir(), "dark.txt") }

func lightsBack() {
	if _, err := os.Stat(darkMark()); err != nil {
		return
	}
	for i := 0; i < 4; i++ {
		if all, did, _ := switchMonitors(monitorsOf, screenCount, false, 700*time.Millisecond); did == all || did > 0 && i > 0 {
			break
		}
	}
	os.Remove(darkMark())
}

// goDark runs on the room's own goroutine only.
func goDark(dark bool) screenState {
	if !dark {
		lightsBack()
		if hidden != nil {
			hidden.close()
			hidden = nil
		}
		logf("screen on")
		return screenState{State: lit}
	}
	c, err := newCover()
	if err != nil {
		logf("cover: %v", err)
	}
	hidden = c
	all, did, lost := 1, 0, false
	if !loses {
		os.WriteFile(darkMark(), nil, 0o600)
		all, did, lost = switchMonitors(monitorsOf, screenCount, true, 2500*time.Millisecond)
		if lost {
			loses = true
		}
		if did == 0 && !lost {
			os.Remove(darkMark())
		}
	}
	logf("screen off: %d of %d monitors, covered %v, lost %v", did, all, c != nil, lost)
	switch {
	case did == all:
		return screenState{State: off}
	case c != nil && did > 0:
		return screenState{State: black, Why: "One of its screens can't be switched off from here, so that one is black"}
	case c != nil && loses:
		return screenState{State: black, Why: "It's black, not off. That PC loses its monitor when it's switched off"}
	case c != nil:
		return screenState{State: black, Why: "It's black, not off. That screen can't be switched off from here"}
	}
	lightsBack()
	return screenState{State: lit, Why: "That PC can't turn its screen off"}
}

// cover is the black window. Each of Windows' desktops needs its own, on its own thread.
type cover struct {
	stop chan struct{}
	done chan struct{}
}

func newCover() (*cover, error) {
	c := &cover{stop: make(chan struct{}), done: make(chan struct{})}
	first := make(chan error, 1)
	go func() {
		defer close(c.done)
		for i := 0; ; i++ {
			up, gone := make(chan error, 1), make(chan struct{})
			go func() {
				defer close(gone)
				runtime.LockOSThread() // never unlocked: the window's thread ends with it
				coverOne(c.stop, up)
			}()
			err := <-up
			if i == 0 {
				first <- err
				if err != nil {
					<-gone
					return
				}
			} else if err != nil {
				logf("cover: %v", err)
			}
			<-gone
			select {
			case <-c.stop:
				return
			case <-time.After(30 * time.Millisecond):
			}
			if err != nil { // the lock screen may not have it, but the next desktop can
				select {
				case <-c.stop:
					return
				case <-time.After(time.Second):
				}
			}
		}
	}()
	if err := <-first; err != nil {
		return nil, err
	}
	return c, nil
}

func (c *cover) close() { close(c.stop); <-c.done }

func inputDesktop() string {
	h, _, _ := pOpenInputDesktop.Call(0, 0, 0x10000000)
	if h == 0 {
		return ""
	}
	defer pCloseDesktop.Call(h)
	return deskName(h)
}

type rawDevice struct {
	Page, Usage uint16
	Flags       uint32
	Hwnd        uintptr
}

var coverProc uintptr

// coverOne covers the desktop that's showing until that changes or stop closes.
func coverOne(stop chan struct{}, up chan error) {
	var on desk
	if err := on.follow(); err != nil {
		up <- err
		return
	}
	before := lightPoints()
	var inst windows.Handle
	windows.GetModuleHandleEx(0, nil, &inst)
	if coverProc == 0 {
		coverProc = syscall.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
			if uint32(msg) == 0xFF && usedThere(lp) {
				go room.touched()
			}
			r, _, _ := pDefWindowProc.Call(hwnd, msg, wp, lp)
			return r
		})
	}
	ink, _, _ := pGetStockObject.Call(4)
	wc := wndClass{Proc: coverProc, Inst: uintptr(inst), Brush: ink, Name: utf16("NextRoomDark")}
	wc.Size = uint32(unsafe.Sizeof(wc))
	pRegisterClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	x, y, w, h := metric(76), metric(77), metric(78), metric(79) // all the screens together
	// Layered and transparent: clicks go through. Topmost, no taskbar button, never active.
	hwnd, _, e := pCreateWindowEx.Call(0x08080028|0x80, u("NextRoomDark"), u("Next Room dark"), 0x80000000,
		uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0, 0, uintptr(inst), 0)
	if hwnd == 0 {
		up <- fmt.Errorf("window: %w", e)
		return
	}
	defer pDestroyWindow.Call(hwnd)
	pSetLayered.Call(hwnd, 0, 255, 2)
	if !trustCover {
		// Without this the person controlling it would see black too, so make sure of it first.
		ok, _, e := pSetAffinity.Call(hwnd, 0x11)
		var got uint32
		sure, _, _ := pGetAffinity.Call(hwnd, uintptr(unsafe.Pointer(&got)))
		if ok == 0 || sure == 0 || got != 0x11 {
			up <- fmt.Errorf("this Windows can't leave it out of the picture: %v", e)
			return
		}
	}
	raw := []rawDevice{{1, 6, 0x100, hwnd}, {1, 2, 0x100, hwnd}} // keyboard and mouse, wherever they're typing
	pRegisterRaw.Call(uintptr(unsafe.Pointer(&raw[0])), 2, unsafe.Sizeof(raw[0]))
	put := func() {
		pSetWindowPos.Call(hwnd, ^uintptr(0), uintptr(metric(76)), uintptr(metric(77)), uintptr(metric(78)), uintptr(metric(79)), 0x50)
	}
	put()
	pump := func() {
		var m message
		for {
			if ok, _, _ := pPeekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1); ok == 0 {
				return
			}
			pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
		}
	}
	if !trustCover && before > 8 {
		for i := 0; i < 15; i++ {
			pump()
			time.Sleep(20 * time.Millisecond)
		}
		if lightPoints() == 0 {
			up <- errors.New("the cover shows in the picture too")
			return
		}
	}
	up <- nil
	for i := 0; ; i++ {
		pump()
		select {
		case <-stop:
			return
		case <-time.After(30 * time.Millisecond):
		}
		if i%8 == 0 {
			if n := inputDesktop(); n != "" && n != on.name {
				return
			}
			put() // over anything that came up since
		}
	}
}

// lightPoints counts places on the main screen that aren't black, out of 256.
func lightPoints() int {
	var cam camera
	defer cam.close()
	if cam.shoot() != nil {
		return 0
	}
	n := 0
	for i := 0; i < 256; i++ {
		p := cam.px[((i/16*2+1)*cam.h/32*cam.w+(i%16*2+1)*cam.w/32)*4:]
		if max(p[0], p[1], p[2]) > 8 {
			n++
		}
	}
	return n
}

// usedThere tells a real key or mouse button from one that was sent here: only real ones
// come from a device.
func usedThere(lp uintptr) bool {
	var b [128]byte
	n := uint32(len(b))
	r, _, _ := pGetRaw.Call(lp, 0x10000003, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&n)), 24)
	if int32(r) < 32 {
		return false
	}
	return realTouch(b[:r])
}

func realTouch(b []byte) bool {
	kind, device := *(*uint32)(unsafe.Pointer(&b[0])), *(*uintptr)(unsafe.Pointer(&b[8]))
	if device == 0 {
		return false
	}
	return kind == 1 || kind == 0 && *(*uint16)(unsafe.Pointer(&b[28])) != 0
}

// powerOff shuts this PC down or restarts it. Programs with unsaved work may still ask, and
// that question can be answered from the other PC.
func powerOff(v *visit, again bool) {
	what := "shut down"
	if again {
		what = "restart"
	}
	logf("%s asked this PC to %s", v.from, what)
	room.ask(v, false)
	time.Sleep(300 * time.Millisecond)
	err := errors.New("this copy is only for trying things out")
	if extra == "" {
		if err = mayShutDown(); err == nil {
			if ok, _, e := pInitiateShutdown.Call(0, 0, 0, 0, uintptr(b2i(again)), 0x80000000); ok == 0 { // planned
				err = e
			}
		}
	}
	if err != nil {
		logf("%s: %v", what, err)
		s := room.now()
		s.Why = "It couldn't " + what + ": " + err.Error()
		tellScreen([]*visit{v}, s)
	}
}
