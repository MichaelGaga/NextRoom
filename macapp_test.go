//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"image"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// The numbers mac_darwin.m has to know.
func TestMacNumbers(t *testing.T) {
	if bAtLogin != 127 || bQuit != 131 || bBig != 132 || bFull != 138 {
		t.Fatal(bAtLogin, bQuit, bBig)
	}
}

// paper is a window nobody sees. Everything on it runs one after the other, like on a Mac.
type paper struct {
	mu     sync.Mutex
	do     chan func()
	shown  scene
	typed  map[int]string
	asked  []string
	answer bool
	board  copied
	pics   map[int]int
	wrote  clip
	files  []string
	up     bool
	gone   bool
	covers bool
	holds  bool
}

func (p *paper) later(f func())                                 { p.do <- f }
func (p *paper) scene(b []byte)                                 { p.shown = scene{}; json.Unmarshal(b, &p.shown) }
func (p *paper) value(n int) string                             { return p.typed[n] }
func (p *paper) picture(slot int, c *canvas, r image.Rectangle) { p.pics[slot] += r.Dx() * r.Dy() }
func (p *paper) ask(text, yes, no string, then func(bool)) {
	p.asked = append(p.asked, text)
	p.later(func() { then(p.answer) })
}
func (p *paper) seq() uint32                 { return p.board.seq }
func (p *paper) read() copied                { return p.board }
func (p *paper) write(c clip) error          { p.wrote = c; p.board.seq++; return nil }
func (p *paper) writeFiles(l []string) error { p.files = l; p.board.seq++; return nil }
func (p *paper) pick(string, func([]string)) {}
func (p *paper) reveal(string)               {}
func (p *paper) appear(on bool)              { p.up = on }
func (p *paper) full(on bool) int            { p.covers = on; return 0 }
func (p *paper) hold(on bool)                { p.holds = on }
func (p *paper) front() bool                 { return true }
func (p *paper) notify(string, string)       {}
func (p *paper) quit()                       { p.gone = true }

func (p *paper) says(s string) bool {
	for _, e := range p.shown.Els {
		if strings.Contains(e.T, s) {
			return true
		}
	}
	return false
}

func TestMacApp(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	var keys []byte
	var mu sync.Mutex
	pc := startPC(t, "127.0.0.51", "abcd", "Study PC", 7, func() source { return newPretend("typing") })
	pc.saw = func(v *visit, k byte, b []byte) {
		if k == cKey || k == cMove || k == cButton || k == cWheel {
			mu.Lock()
			keys = append(append(append(keys, k), b...), ' ')
			mu.Unlock()
		}
	}
	p := &paper{do: make(chan func(), 9999), typed: map[int]string{}, pics: map[int]int{}, answer: true}
	a := newMacApp(p)
	a.host = &paperHost{}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.After(8 * time.Second); len(p.do) > 0 || !ok(); {
			select {
			case f := <-p.do:
				f()
			case <-time.After(20 * time.Millisecond):
			case <-end:
				t.Fatal("never: ", what, p.shown)
			}
		}
	}
	look.Lock() // no searching here
	look.at, look.seen = time.Now().Add(time.Hour), []found{{"127.0.0.51", "Study PC", "07000000000000000000000000000000"}}
	look.Unlock()
	defer func() { look.Lock(); look.at = time.Time{}; look.Unlock() }()
	a.begin()
	until("the list", func() bool { return p.shown.Page == "add" && p.says("Study PC") })
	a.press(bFound)
	until("its address", func() bool {
		for _, e := range p.shown.Els {
			if e.ID == bAddr {
				return e.T == "127.0.0.51"
			}
		}
		return false
	})
	a.press(bConnect)
	until("asks for a password", func() bool { return p.says("type its password") })
	p.typed[bAddr], p.typed[bPw] = "Study PC", "wrong"
	a.press(bConnect)
	until("a wrong password", func() bool { return p.shown.Page == "add" && p.says("Wrong password") })
	if len(a.pcs) != 0 {
		t.Fatal("kept one that never worked")
	}
	p.typed[bPw] = "abcd"
	a.press(bConnect)
	until("the big picture", func() bool {
		return p.shown.Page == "big" && p.says("pictures a second") && p.pics[a.slots[a.big]] >= 1920*1080
	})
	for _, e := range p.shown.Els {
		if e.K == "pic" && (e.W*1080/1920-e.H > 1 || e.X < 0 || e.Y < macBar || e.Y+e.H > a.H) {
			t.Error("the picture is out of place", e)
		}
	}
	a.key(55, true) // Command+C
	a.key(8, true)
	a.key(8, false)
	a.key(55, false)
	a.mouse(100, 70000, 0, true)
	a.mouse(100, 200, 0, false)
	a.wheel(-120)
	a.key(56, true) // and Shift left down
	want := func(l ...[]byte) string {
		s := ""
		for _, b := range l {
			s += string(b) + " "
		}
		return s
	}
	until("the keys", func() bool { mu.Lock(); defer mu.Unlock(); return strings.Count(string(keys), "k") >= 5 })
	mu.Lock()
	k := func(vk, sc int, up byte) []byte { return append(append([]byte{cKey}, u16(vk, sc)...), 0, up) }
	m := func(x, y int) []byte { return append([]byte{cMove}, u16(x, y)...) }
	if w := want(k(0x11, 0x1D, 0), k('C', 0x2E, 0), k('C', 0x2E, 1), k(0x11, 0x1D, 1), m(100, 65535), []byte{cButton, 0, 1},
		m(100, 200), []byte{cButton, 0, 0}, append([]byte{cWheel}, u16(-120)...), k(0x10, 0x2A, 0)); string(keys) != w {
		t.Errorf("%q\n%q", keys, w)
	}
	keys = nil
	mu.Unlock()
	a.focus(false)
	until("Shift let go", func() bool { mu.Lock(); defer mu.Unlock(); return len(keys) > 0 && keys[len(keys)-2] == 1 })
	mu.Lock()
	keys = nil
	mu.Unlock()
	a.key(59, true) // Control and a click
	a.mouse(100, 200, 0, true)
	a.mouse(100, 200, 0, false)
	a.key(59, false)
	until("a right click", func() bool { mu.Lock(); defer mu.Unlock(); return strings.Count(string(keys), "b") >= 2 })
	mu.Lock()
	if w := want(k(0x11, 0x1D, 0), m(100, 200), k(0x11, 0x1D, 1), []byte{cButton, 1, 1}, m(100, 200), []byte{cButton, 1, 0}); string(keys) != w {
		t.Errorf("%q\n%q", keys, w)
	}
	keys = nil
	mu.Unlock()
	a.press(bFull)
	pic := func() (r el) {
		for _, e := range p.shown.Els {
			if e.K == "pic" {
				r = e
			}
		}
		return
	}
	if e := pic(); !p.covers || !p.holds || !p.says(barSays) || !p.says("Exit full screen") || p.says("Disconnect") || e.W != a.W && e.H != a.H {
		t.Error("full screen", p.covers, p.holds, e)
	}
	a.key(55, true) // Command+Tab
	a.key(48, true)
	a.key(48, false)
	a.key(55, false)
	until("Alt+Tab there", func() bool { mu.Lock(); defer mu.Unlock(); return strings.Count(string(keys), "k") >= 6 })
	mu.Lock()
	if w := want(k(0x11, 0x1D, 0), k(0x11, 0x1D, 1), k(0x12, 0x38, 0), k(9, 0x0F, 0), k(9, 0x0F, 1), k(0x12, 0x38, 1)); string(keys) != w {
		t.Errorf("%q\n%q", keys, w)
	}
	mu.Unlock()
	a.barAt = time.Time{}
	a.watchFull(500, 400, true, false)
	if p.says("Exit full screen") {
		t.Error("the bar stays")
	}
	a.watchFull(500, 0, true, false)
	a.barAt = a.barAt.Add(-time.Second)
	a.watchFull(500, 0, true, false)
	if !p.says("Exit full screen") {
		t.Error("no way out")
	}
	a.press(bAltTab)
	if p.holds || !p.says("Command+Tab here: on") {
		t.Error("still held")
	}
	a.press(bAltTab)
	a.press(bUnfull)
	if p.covers || p.holds || !p.says("Disconnect") {
		t.Error("still full")
	}
	a.press(bFull)
	a.press(bAll)
	if p.covers || a.full {
		t.Error("full without a picture")
	}
	a.press(bCard)
	until("big again", func() bool { return p.shown.Page == "big" && p.says("pictures a second") })
	a.press(bCopy)
	if !strings.Contains(fromWide(p.wrote[clipText]), "Next Room "+version) {
		t.Error("copy speed", p.wrote)
	}
	a.press(bAll)
	until("all of them", func() bool { return p.shown.Page == "wall" && p.says("Live. Press the picture") })
	a.press(bRename)
	p.typed[bNewName] = "Fight room"
	a.press(bSaveName)
	until("the name", func() bool { return p.says("Fight room") })
	a.press(bTray)
	a.press(bTray)
	a.press(bAtLogin)
	if !atLogin() || !p.says("Start when I sign in") {
		t.Error("sign-in")
	}
	a.press(bAtLogin)
	if atLogin() {
		t.Error("still starts")
	}
	a.press(bControl)
	a.press(bTurnOn)
	if !p.says("abcd-efgh") || !p.says("Write it down") || !a.opts.Shares || !atLogin() {
		t.Error("not turned on", p.shown)
	}
	withSettings(func(s *settings) bool {
		s.Allowed = []pass{{ID: "1", Name: "One"}, {ID: "2", Name: "Two"}}
		return true
	})
	a.press(bRemove)
	if p.says("One") || !p.says("Two") {
		t.Error("still allowed")
	}
	a.press(bBack)
	if keptPassword() != "" {
		t.Error("still kept")
	}
	a.press(bControl)
	if p.says("abcd-efgh") || !p.says("Two") {
		t.Error("shown again")
	}
	a.press(bTurnOff)
	if a.opts.Shares || !p.says("with nobody here") {
		t.Error("still on")
	}
	a.press(bAtLogin)
	a.press(bBack)
	a.close()
	until("disconnected in the menu bar", func() bool { a.pcs[0].mu.Lock(); defer a.pcs[0].mu.Unlock(); return !p.up && !a.pcs[0].live })
	a.reopen()
	until("not connected", func() bool { return p.up && p.says(notConnected) })
	b := newMacApp(p)
	b.host = &paperHost{} // as if started again
	b.begin()
	until("remembered", func() bool { return p.shown.Page == "wall" && p.says("Fight room") && p.says(notConnected) })
	b.press(bCard)
	until("back with one press", func() bool { return p.shown.Page == "big" && p.says("pictures a second") })
	b.press(bRestart)
	if len(p.asked) == 0 || !strings.Contains(p.asked[len(p.asked)-1], "connected right now") && !strings.Contains(p.asked[len(p.asked)-1], "older version") {
		t.Error(p.asked)
	}
	b.press(bAll)
	b.press(bForget)
	until("forgotten", func() bool { return len(b.pcs) == 0 && p.shown.Page == "add" })
	if f, _ := savedFile(); f != "" {
		if s, _ := os.Stat(f); s == nil || s.Mode().Perm() != 0o600 {
			t.Error("others can read it")
		}
	}
	b.press(bQuit)
	if !p.gone {
		t.Error("it stays")
	}
	for _, d := range append(a.pcs, b.pcs...) {
		d.set(func() { d.closed = true })
		d.hangUp()
	}
}

type paperHost struct{ up bool }

func (h *paperHost) on() bool { return h.up }
func (h *paperHost) set() (string, error) {
	return "abcd-efgh", writeSettings(settings{Salt: strings.Repeat("0", 32), Key: strings.Repeat("0", 64)})
}
func (h *paperHost) start() error      { h.up = true; return nil }
func (h *paperHost) stop()             { h.up = false }
func (h *paperHost) may() (bool, bool) { return true, false }
func (h *paperHost) askMay(bool)       {}

func TestMacUpdateButton(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	p := &paper{do: make(chan func(), 100), typed: map[int]string{}, pics: map[int]int{}}
	a := newMacApp(p)
	a.host = &paperHost{}
	a.W, a.H = 1180, 750
	a.upd = &looker{poke: make(chan struct{}, 1)}
	run := func() {
		for len(p.do) > 0 {
			(<-p.do)()
		}
		a.draw()
	}
	a.show("add")
	if !p.says("Update") {
		t.Fatal("no Update button")
	}
	a.press(bUpdate)
	a.press(bUpdate)
	if !p.says("Checking") || len(a.upd.poke) != 1 {
		t.Fatal("doesn't look")
	}
	a.lookedForUpdates(nil)
	run()
	if len(p.asked) != 1 || !strings.Contains(p.asked[0], "Next Room "+version+", the newest") || p.says("Checking") {
		t.Fatal(p.asked)
	}
	a.lookedForUpdates(nil) // the hourly look says nothing
	run()
	a.press(bUpdate)
	a.lookedForUpdates(errors.New("GitHub said 500"))
	run()
	if len(p.asked) != 2 || !strings.Contains(p.asked[1], "GitHub said 500. Wait a bit and press") {
		t.Fatal(p.asked)
	}
	a.press(bUpdate)
	a.offer(release{Version: "999.1"})
	run()
	if !p.says("Updating") || !a.pressed.Load() {
		t.Fatal("found but not put in")
	}
}
