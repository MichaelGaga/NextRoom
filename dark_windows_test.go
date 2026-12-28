package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestRealTouch(t *testing.T) {
	b := make([]byte, 48)
	put := func(kind uint32, device uint64, buttons uint16) []byte {
		binary.LittleEndian.PutUint32(b, kind)
		binary.LittleEndian.PutUint64(b[8:], device)
		binary.LittleEndian.PutUint16(b[28:], buttons)
		return b
	}
	for i, c := range []struct {
		b    []byte
		want bool
	}{{append([]byte{}, put(1, 7, 0)...), true}, {append([]byte{}, put(1, 0, 0)...), false}, {append([]byte{}, put(0, 7, 0)...), false},
		{append([]byte{}, put(0, 7, 1)...), true}, {append([]byte{}, put(0, 0, 1)...), false}} {
		if realTouch(c.b) != c.want {
			t.Error(i)
		}
	}
}

// wine is the stand-in for Windows these tests also run in.
func wine() bool {
	return windows.NewLazySystemDLL("ntdll.dll").NewProc("wine_get_version").Find() == nil
}

// The stand-in for Windows can't leave a window out of a copy, so without trustCover the
// cover has to refuse, and with it the screen really does go black and come back.
func TestCover(t *testing.T) {
	runtime.LockOSThread()
	page, _, _ := pCreateWindowEx.Call(0, u("STATIC"), u("page"), 0x90000006, 9, 9, uintptr(metric(0)-60), uintptr(metric(1)-60), 0, 0, 0, 0) // white
	defer pDestroyWindow.Call(page)
	wait := func(d time.Duration) {
		for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			var m message
			for ok := uintptr(1); ok != 0; {
				if ok, _, _ = pPeekMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0, 1); ok != 0 {
					pDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
				}
			}
		}
	}
	wait(500 * time.Millisecond)
	if n := lightPoints(); n < 9 {
		t.Skip("the screen is black already: ", n)
	}
	if !wine() { // TestRealCover is the one for real Windows
		t.Skip("covers really are left out of copies here")
	}
	if c, err := newCover(); err == nil {
		c.close()
		t.Error("it said it could hide")
	} else {
		t.Log("refused:", err)
	}
	if lightPoints() < 9 {
		t.Fatal("left a cover behind")
	}
	trustCover = true
	defer func() { trustCover = false }()
	c, err := newCover()
	if err != nil {
		t.Fatal(err)
	}
	wait(900 * time.Millisecond)
	if n := lightPoints(); n != 0 {
		t.Error("still showing", n)
	}
	if err := mouse(30000, 30000, 0, 0x8001); err != nil {
		t.Error(err)
	}
	mouse(0, 0, 0, 2)
	mouse(0, 0, 0, 4)
	start := time.Now()
	c.close()
	if time.Since(start) > time.Second {
		t.Error("slow to go")
	}
	wait(900 * time.Millisecond)
	if lightPoints() < 9 {
		t.Error("didn't come back")
	}
	t.Log(len(screens()), "screens,", len(realMonitors()), "monitors that take orders")
}

func TestGoDark(t *testing.T) {
	dir := t.TempDir()
	os.Setenv("ProgramFiles", dir)
	os.MkdirAll(filepath.Dir(darkMark()), 0o755)
	trustCover = true
	m := &pretendMonitor{p: 1}
	monitorsOf = func() []monitor { return []monitor{m} }
	defer func() { trustCover, monitorsOf = false, realMonitors }()
	if s := goDark(true); s.State != off || m.p != 4 {
		t.Error(s, m.p)
	}
	if _, err := os.Stat(darkMark()); err != nil {
		t.Error("nothing left to say it's off", err)
	}
	if s := goDark(false); s.State != lit || m.p != 1 || hidden != nil {
		t.Error(s, m.p)
	}
	if _, err := os.Stat(darkMark()); err == nil {
		t.Error("the mark is still there")
	}
	m.deaf = true
	if s := goDark(true); s.State != black || s.Why == "" {
		t.Error(s)
	}
	goDark(false)
	// It was stopped with the monitor off: the next one puts it back on.
	m.deaf, m.p = false, 4
	os.WriteFile(darkMark(), nil, 0o600)
	if lightsBack(); m.p != 1 {
		t.Error("still off")
	}
	trustCover = false // neither works
	m.deaf = true
	if s := goDark(true); (s.State == lit) != wine() || s.Why == "" {
		t.Error(s)
	}
	goDark(false)
}
