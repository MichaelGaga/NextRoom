package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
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
		if b, _ := filepath.Glob(os.Getenv("SystemRoot") + `\INF\xusb22.inf`); len(b) == 0 {
			b, _ := exec.Command("pnputil", "/enum-devices", "/instanceid", `USB\VID_045E&PID_028E*`, "/drivers").CombinedOutput()
			c, _ := exec.Command("powershell", "-NoProfile", "-Command", "Get-PnpDevice -PresentOnly | ? InstanceId -like '*VID_045E*' | fl *").CombinedOutput()
			t.Skipf("this Windows comes without Microsoft's Xbox controller driver\n%s\n%s", b, c)
		}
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
