package main

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
	"unsafe"
)

// These try the parts that only real Windows has. They install a driver and black out the
// screen, so they run only where NRT_REAL is set, on GitHub's computers.
func onlyReal(t *testing.T) {
	if os.Getenv("NRT_REAL") == "" {
		t.Skip()
	}
}

func TestRealDriver(t *testing.T) {
	onlyReal(t)
	os.Setenv("ProgramFiles", t.TempDir())
	os.MkdirAll(secretDir(), 0o755)
	if len(padPaths()) == 0 {
		if err := installPads(); err != nil {
			b, _ := os.ReadFile(logFile())
			t.Fatal(err, string(b))
		}
	}
	if s := padsHere(); s.State != padReady {
		t.Fatal(s)
	}
	bus, err := openVigem()
	if err != nil {
		t.Fatal(err)
	}
	defer bus.close()
	x := openXinput()
	shook := make(chan [2]byte, 20)
	p, err := bus.plug(func(l, s byte) { shook <- [2]byte{l, s} })
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := filepath.Glob(os.Getenv("SystemRoot") + `\INF\xusb22.inf`); len(b) == 0 {
		t.Skip("plugged in, but this Windows comes without Microsoft's Xbox controller driver")
	}
	want := padReport{0x10, 0x10, 77, 88, 1, 2, 3, 4, 5, 6, 7, 8}
	slot := -1
	first := time.Now()
	for end := first.Add(60 * time.Second); slot < 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if err := p.send(want); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < maxPads; i++ {
			if r, ok := x.read(i); ok && r == want {
				slot = i
			}
		}
	}
	if slot < 0 {
		t.Fatal("Windows doesn't see the controller")
	}
	t.Log("Windows took", time.Since(first), "to set it up. Slow start:", p.(*vigemPad).settling())
	start := time.Now()
	n := 0
	for ; n < 200; n++ { // how quickly a button gets through
		want[4] = byte(n)
		p.send(want)
		for r := (padReport{}); r != want && time.Since(start) < 10*time.Second; {
			r, _ = x.read(slot)
		}
	}
	t.Logf("in slot %d, a change takes %v", slot, time.Since(start)/200)
	x.rumble(slot, 200, 100)
	for got := false; !got; {
		select {
		case s := <-shook:
			got = s == [2]byte{200, 100}
		case <-time.After(5 * time.Second):
			t.Fatal("no rumble")
		}
	}
	p.unplug()
	time.Sleep(time.Second)
	if _, ok := x.read(slot); ok {
		t.Error("still plugged in")
	}
}

// The cover has to be black to someone looking and missing from every copy of the screen.
func TestRealCover(t *testing.T) {
	onlyReal(t)
	runtime.LockOSThread()
	n := lightPoints()
	t.Log("light places before:", n, "screens:", len(screens()), "that take orders:", len(realMonitors()))
	c, err := newCover()
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	time.Sleep(time.Second)
	if m := lightPoints(); n > 8 && m < n/2 {
		t.Error("the cover shows in the copy", n, m)
	}
	s := &screen{}
	defer s.close()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end) && (s.g == nil || !s.g.up); time.Sleep(20 * time.Millisecond) {
		if _, _, _, err := s.shoot(); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("copied with:", s.how())
	px, _, _, err := s.shoot()
	if err != nil {
		t.Fatal(err)
	}
	light := 0
	for i := 0; i < len(px); i += 4000 {
		if max(px[i], px[i+1], px[i+2]) > 8 {
			light++
		}
	}
	if n > 8 && light < len(px)/4000/4 {
		t.Error("the cover shows in the graphics card's copy", light)
	}
}

// Setting up, being controlled and removing, as the real service.
func TestRealService(t *testing.T) {
	onlyReal(t)
	exe := os.Getenv("NRT_EXE")
	if exe == "" {
		t.Skip()
	}
	if err := quiet(`WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-Command", "Start-Process -FilePath '"+exe+"' -ArgumentList '--setup'"); err != nil {
		t.Fatal(err)
	}
	show := func() {
		b, _ := os.ReadFile(logFile())
		t.Log(string(b))
	}
	defer show()
	for end := time.Now().Add(60 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		if _, ok := readSettings(settingsFile()); ok && selfCheck() == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("it never answered")
		}
	}
	t.Log("installed in", filepath.Dir(installedExe()))
}

// Plays a tone on this computer and listens to its speakers, the way the two PCs do.
func TestRealSound(t *testing.T) {
	onlyReal(t)
	quiet(`net.exe`, "start", "Audiosrv")
	stop := make(chan struct{})
	var mu sync.Mutex
	var got []int16
	trouble := make(chan error, 1)
	go func() {
		trouble <- listenHere(func(b []byte) {
			mu.Lock()
			for i := 0; i+3 < len(b); i += 4 {
				got = append(got, int16(binary.LittleEndian.Uint16(b[i:])))
			}
			mu.Unlock()
		}, stop)
	}()
	at := 0
	go playHere(func(out []int16) {
		b := tone(at, len(out)/2)
		for i := range out {
			out[i] = int16(binary.LittleEndian.Uint16(b[2*i:]))
		}
		at += len(out) / 2
	}, stop)
	select {
	case err := <-trouble:
		b, _ := os.ReadFile(logFile())
		if err == errNoSound {
			t.Skip("this computer has nothing to play sound on. ", string(b))
		}
		t.Fatal(err, string(b))
	case <-time.After(5 * time.Second):
	}
	close(stop)
	mu.Lock()
	defer mu.Unlock()
	ups, last := 0, int16(0)
	for _, x := range got {
		if last < 0 && x >= 0 {
			ups++
		}
		last = x
	}
	secs := float64(len(got)) / soundRate
	t.Logf("%.1f seconds heard, %.1f Hz", secs, float64(ups)/max(secs, 0.1))
	if hz := float64(ups) / max(secs, 0.1); secs < 3 || hz < 430 || hz > 450 {
		t.Error("that isn't what was played")
	}
}

// The orange bar shrinks, comes back, can be dragged and stays where it's let go.
func TestRealNotice(t *testing.T) {
	onlyReal(t)
	os.Setenv("ProgramFiles", t.TempDir())
	os.MkdirAll(secretDir(), 0o755)
	v := &visit{}
	v.named.Store("Study PC")
	v.full.Store(true)
	nowMu.Lock()
	now = append(now, v)
	nowMu.Unlock()
	defer func() {
		nowMu.Lock()
		now = nil
		nowMu.Unlock()
		showPill()
	}()
	go pill()
	W, H := metric(0), metric(1)
	to := func(x, y int) { mouse(x*65535/W, y*65535/H, 0, 0x8001) }
	where := func(what string, high, bottom bool) (r rect) {
		t.Helper()
		pGetWindowRect.Call(pillWin.hwnd, uintptr(unsafe.Pointer(&r)))
		t.Log(what, r)
		if (r.B-r.T > 20) != high || (r.B == int32(H)) != bottom || (r.T == 0) == bottom {
			t.Error("not as it should be:", what)
		}
		return
	}
	to(200, 400)
	time.Sleep(2 * time.Second)
	where("at first", true, false)
	time.Sleep(4 * time.Second)
	where("the line", false, false)
	to(W/2, 1)
	time.Sleep(900 * time.Millisecond)
	r := where("with the mouse on it", true, false)
	x := int(r.L) + 20
	to(x, 12)
	mouse(0, 0, 0, 2)
	for i := 0; i <= 40; i++ {
		to(x+i*6, 12+i*15)
		time.Sleep(15 * time.Millisecond)
	}
	mouse(0, 0, 0, 4)
	time.Sleep(200 * time.Millisecond)
	r = where("dragged", true, true)
	to(200, 200)
	time.Sleep(1500 * time.Millisecond)
	l := where("the line there", false, true)
	if d := (l.L+l.R)/2 - (r.L+r.R)/2; d < -2 || d > 2 {
		t.Error("it moved by", d)
	}
	if n := loadNotice(noticeFile()); !n.Low || n.Middle <= 500 {
		t.Error("not remembered", n)
	}
}

// The whole thing on real Windows, with keys pressed the way a program can press them.
func TestRealFull(t *testing.T) {
	onlyReal(t)
	runtime.LockOSThread()
	loadPointers()
	note := exec.Command("notepad.exe") // something for Alt+Tab to go to
	note.Start()
	time.Sleep(2 * time.Second)
	defer func() { note.Process.Kill(); win = nil }()
	win = makeWindow("Next Room", 0, 0x00CF0000, 1180, 780)
	w := win
	w.tray = &tray{}
	d := newDevice("10.0.0.1", "x")
	d.live = true
	w.pcs, w.big = []*device{d}, d
	w.show("big")
	pump := func(long time.Duration) {
		var m message
		for end := time.Now().Add(long); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			for {
				if r, _, _ := pPeekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1); r == 0 {
					break
				}
				pTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
				pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
			}
		}
	}
	front := func() bool { f, _, _ := pForeground.Call(); return f == w.hwnd }
	tap := func(vks ...int) {
		for up := 0; up < 2; up++ {
			for i := range vks {
				vk := vks[i]
				if up == 1 {
					vk = vks[len(vks)-1-i]
				}
				in := input{kind: 1}
				*(*uint16)(unsafe.Pointer(&in.data)) = uint16(vk)
				*(*uint32)(unsafe.Pointer(&in.data[4])) = uint32(up * 2)
				if err := inject(in); err != nil {
					t.Fatal(err)
				}
				pump(60 * time.Millisecond)
			}
		}
		pump(1200 * time.Millisecond)
	}
	toFront := user32.NewProc("SetForegroundWindow")
	bring := func() {
		for i := 0; i < 20 && !front(); i++ {
			tap(0x12) // Windows lets a window come forward after a key
			toFront.Call(w.hwnd)
			pump(200 * time.Millisecond)
		}
	}
	pShowWindow.Call(w.hwnd, 3)
	bring()
	if !front() {
		t.Skip("this Windows doesn't let the window come forward")
	}
	w.setFull(true)
	var mu sync.Mutex
	var got []string
	was := grab.passItOn
	grab.passItOn = func(vk, sc, ext int, up bool) {
		mu.Lock()
		got = append(got, fmt.Sprintf("%x", vk))
		mu.Unlock()
		was(vk, sc, ext, up)
	}
	pump(500 * time.Millisecond)
	var r rect
	pGetWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	at, _, _ := user32.NewProc("WindowFromPoint").Call(uintptr(uint32(r.R/2)) | uintptr(uint32(r.B-5))<<32)
	t.Log("covers", r, "screen", w.screen(), "hook", grab.working, "in front at the bottom:", at == w.hwnd)
	if r != w.screen() || at != w.hwnd {
		t.Error("it doesn't cover the screen")
	}
	for _, k := range [][]int{{0x5B}, {0x12, 9}, {0x5B, 'D'}, {0x11, 0x1B}, {0x12, 0x1B}, {0x5B, 'E'}, {0x5B, 9}, {0x12, 0x73}, {0x12, 0x20}} {
		mu.Lock()
		got = nil
		mu.Unlock()
		tap(k...)
		mu.Lock()
		if !front() || len(got) != 2*len(k) {
			t.Errorf("%x: still in front %v, the other PC got %v", k, front(), got)
		}
		mu.Unlock()
		bring()
	}
	w.flipAltTab()
	mu.Lock()
	got = nil
	mu.Unlock()
	tap(0x12, 9)
	mu.Lock()
	t.Log("Alt+Tab here: on. Still in front:", front(), "the other PC got", got)
	if front() {
		t.Error("Alt+Tab didn't get out")
	}
	mu.Unlock()
	w.flipAltTab()
	bring()
	w.setFull(false)
	pump(500 * time.Millisecond)
	z, _, _ := user32.NewProc("IsZoomed").Call(w.hwnd)
	pGetWindowRect.Call(w.hwnd, uintptr(unsafe.Pointer(&r)))
	t.Log("afterwards", r, "maximized", z != 0)
	if z == 0 {
		t.Error("it didn't go back to how it was")
	}
	w.setFull(true)
	bring()
	tap(0x5B, 'L') // only to know
	pump(3 * time.Second)
	h, _, _ := pOpenInputDesktop.Call(0, 0, 0x10000000)
	t.Log("after Win+L: front", front(), "desktop open", h != 0)
	w.unfull()
	pDestroyWindow.Call(w.hwnd)
}
