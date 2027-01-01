//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// The Mac app's window. This half decides what's on it and what every press does; the
// other half (mac_darwin.m) only draws what it's told and passes on presses. Everything
// here runs on the Mac's main thread, so nothing needs a lock but the PCs themselves.

// shell is that other half.
type shell interface {
	later(f func())                                 // on the main thread
	scene(b []byte)                                 // what the window shows, see scene
	picture(slot int, c *canvas, r image.Rectangle) // that part of a PC's picture is new
	value(id int) string                            // what's typed in a box
	ask(text, yes, no string, then func(bool))      // a question, or only a message when no is empty
	seq() uint32                                    // a number that changes when something is copied
	read() copied
	write(c clip) error
	writeFiles(paths []string) error
	pick(title string, then func([]string))
	reveal(dir string)
	appear(on bool)   // the window
	full(on bool) int // cover the screen, and how much of its top a camera takes
	hold(on bool)     // while covering it: no Command+Tab, and the mouse stays
	front() bool
	notify(title, text string)
	quit()
}

// controlled is this Mac when others can control it.
type controlled interface {
	on() bool
	set() (string, error) // a new password
	start() error
	stop()
	may() (screen, input bool) // what macOS lets it do
	askMay(screen bool)
}

// el is one thing in the window. Colours are 0xRRGGBB.
type el struct {
	K          string // fill, text, button, field, check, hit, pic, arrow
	ID         int
	X, Y, W, H int
	T          string `json:",omitempty"`
	Size, Bold int    `json:",omitempty"`
	Ink, Back  int
	Mid        bool `json:",omitempty"` // in the middle, not on the left
	One        bool `json:",omitempty"` // on one line, cut short if it has to be
	On         bool `json:",omitempty"` // ticked, or a password box
	Slot       int  `json:",omitempty"` // whose picture
}

type scene struct {
	Page  string
	Back  int
	Shape int // of the pointer over the big picture
	Els   []el
}

const (
	cInk    = 0x14161A
	cWhite  = 0xFFFFFF
	cOrange = 0xFF8A3D
	cBlue   = 0x8DB8FF
	cRed    = 0xB3121D
	cGrey   = 0xDDDDDD
)

const (
	bAdd = 100 + iota
	bControl
	bSearch
	bAddr
	bPw
	bKeep
	bConnect
	bAsk
	bBack
	bCancel
	bNewName
	bSaveName
	bOwnName
	bAll
	bLeave
	bCopy
	bSend
	bSound
	bDark
	bLock
	bNap
	bRestart
	bPower
	bPad
	bStart
	bShareA
	bShareB
	bAtLogin
	bTray
	bFresh
	bUpdate
	bQuit
	bBig
	bTurnOn
	bTurnOff
	bNewPw
	bMayLook
	bMayUse
	bFull
	bUnfull
	bAltTab
	bFullName

	bRemove = 180
	bFound  = 200
	bCard   = 1000
	bSwitch = 1100
	bForget = 1200
	bRename = 1300
	bSide   = 1400

	macFound   = 8
	macBar     = 108
	macStrip   = 58
	macOptions = 60
	macWide    = 88 // a button in the second row
)

type macApp struct {
	sh   shell
	host controlled
	pw   string // this Mac's new password, shown this once
	W, H int
	page string
	msg  string
	opts options

	pcs      []*device
	slots    map[*device]int
	big      *device
	bigNow   atomic.Pointer[device]
	trying   *device
	editing  *device
	naming   *device
	seen     []found
	looking  bool
	keep     bool
	code     string
	asked    string
	stop     chan struct{}
	copied   time.Time
	held     map[int]winKey // by the Mac's number
	eaten    int
	padsHere atomic.Int32
	hidden   bool
	newer    string
	update   string // what the Update button says
	addr     string // to put in the box when the page opens
	full     bool   // the big picture covers the whole screen
	bar      bool   // with the bar for leaving out
	barAt    time.Time
	notch    int
	asRight  bool // the click that's down is a right click

	mu              sync.Mutex
	dirty           map[*device]image.Rectangle
	posted, posting bool

	last    string
	redrawn time.Time
	upd     *looker
	pressed atomic.Bool
	away    atomic.Bool
	stays   atomic.Bool
}

func newMacApp(sh shell) *macApp {
	return &macApp{sh: sh, W: 1180, H: 750, keep: true, opts: loadOptions(), slots: map[*device]int{}, held: map[int]winKey{}, dirty: map[*device]image.Rectangle{}}
}

func (a *macApp) begin() {
	for _, d := range loadSaved() {
		a.pcs = append(a.pcs, a.tie(d))
	}
	for _, d := range a.pcs {
		go d.run()
	}
	if a.opts.Shares {
		if err := a.host.start(); err != nil {
			a.sh.notify("This Mac can't be controlled now", err.Error())
		}
	}
	a.away.Store(a.hidden)
	a.stays.Store(a.opts.Stays)
	if a.pw = keptPassword(); a.pw != "" && a.opts.Shares && !a.hidden {
		a.show("share")
		a.watchMay()
	} else if len(a.pcs) > 0 {
		a.show("wall")
	} else {
		a.search()
		a.show("add")
	}
	if was := a.opts.Ran; was != number(version) {
		a.opts.Ran = number(version)
		a.opts.save()
		if was != 0 && was < number(version) {
			a.sh.notify("Next Room is up to date", "This Mac now has version "+version+".")
		}
	}
}

// tie connects a PC to this window.
func (a *macApp) tie(d *device) *device {
	n := 1
	for _, s := range a.slots {
		n = max(n, s+1)
	}
	a.slots[d] = n
	d.redraw = func(d *device, r image.Rectangle) {
		a.mu.Lock()
		if old, ok := a.dirty[d]; ok && (old.Empty() || r.Empty()) {
			r = image.Rectangle{}
		} else if ok {
			r = r.Union(old)
		}
		a.dirty[d] = r
		post := !a.posted
		a.posted = true
		a.mu.Unlock()
		if post {
			a.sh.later(a.news)
		}
	}
	d.got = func(kind byte, b []byte) { a.received(d, kind, b) }
	d.changed = func() { a.sh.later(a.keepList) }
	return d
}

func (a *macApp) keepList() {
	a.pcs = unique(a.pcs)
	if err := save(a.pcs); err != nil {
		a.tell("Your PCs couldn't be saved: " + err.Error())
	}
	if a.page == "big" && !slices.Contains(a.pcs, a.big) {
		a.show("wall")
		return
	}
	a.redo()
}

func (a *macApp) tell(s string) { a.sh.ask(s, "OK", "", func(bool) {}) }

// news passes on what changed at the PCs.
func (a *macApp) news() {
	a.mu.Lock()
	list := a.dirty
	a.dirty, a.posted = map[*device]image.Rectangle{}, false
	a.mu.Unlock()
	for i, d := range slices.Clone(a.pcs) {
		r, ok := list[d]
		if !ok {
			continue
		}
		d.mu.Lock()
		if d.live && d.shown && d.pic.px != nil {
			if r.Empty() {
				r = image.Rect(0, 0, d.pic.w, d.pic.h)
			}
			if r = r.Intersect(image.Rect(0, 0, d.pic.w, d.pic.h)); !r.Empty() {
				start := time.Now()
				a.sh.picture(a.slots[d], &d.pic, r)
				d.drawMS = d.drawMS*0.9 + ms(time.Since(start))*0.1
			}
		}
		stuck, why, live := d.stuck, d.why, d.live
		d.mu.Unlock()
		if stuck != "" && (a.trying == d || a.editing == d) && a.page == "big" {
			a.msg = why + ". Check it and try again. Three wrong tries means a 30 second wait."
			if stuck == "gone" {
				a.msg = why + "."
			}
			if a.trying == d { // it never worked, so it isn't one of theirs yet
				a.drop(i, d)
			}
			a.show("add")
			return
		}
		if live && (a.trying == d || a.editing == d) {
			a.trying, a.editing = nil, nil
		}
	}
	// The words don't need to keep up with every picture.
	if time.Since(a.redrawn) > 100*time.Millisecond {
		a.draw()
	} else {
		a.redo()
	}
}

func (a *macApp) drop(i int, d *device) {
	d.mu.Lock()
	d.closed = true
	resting.Delete(d.Addr)
	d.mu.Unlock()
	d.hangUp()
	a.pcs = append(a.pcs[:i:i], a.pcs[i+1:]...)
	delete(a.slots, d)
}

// redo draws again soon.
func (a *macApp) redo() {
	if a.posting {
		return
	}
	a.posting = true
	time.AfterFunc(60*time.Millisecond, func() { a.sh.later(func() { a.posting = false; a.draw() }) })
}

func (a *macApp) show(page string) {
	a.page = page
	if page != "big" {
		a.unfull()
		a.release()
		a.big = nil
	}
	a.bigNow.Store(a.big)
	for _, d := range a.pcs {
		d.view(d == a.big)
	}
	a.last = ""
	a.draw()
}

func (a *macApp) draw() {
	a.redrawn = time.Now()
	b, _ := json.Marshal(a.build())
	if s := string(b); s != a.last {
		a.last = s
		a.sh.scene(b)
	}
}

func (a *macApp) resize(w, h int) {
	a.W, a.H = w, h
	a.draw()
}

// ---- What each page looks like.

type builder struct{ scene }

func (b *builder) fill(x, y, w, h, c int) {
	b.Els = append(b.Els, el{K: "fill", X: x, Y: y, W: w, H: h, Back: c})
}
func (b *builder) text(t string, x, y, w, size, bold, ink int) *el {
	b.Els = append(b.Els, el{K: "text", X: x, Y: y, W: w, H: 400, T: t, Size: size, Bold: bold, Ink: ink})
	return &b.Els[len(b.Els)-1]
}
func (b *builder) line(t string, x, y, w, size, bold, ink int) {
	e := b.text(t, x, y, w, size, bold, ink)
	e.One, e.H = true, size+8
}
func (b *builder) button(id int, t string, x, y, w, h int) {
	e := el{K: "button", ID: id, X: x, Y: y, W: w, H: h, T: t, Size: 16, Bold: 700, Ink: cInk, Back: cWhite}
	if w < 110 {
		e.Size = 13
	}
	switch id {
	case bUnfull:
		e.Back = cOrange
	case bFullName:
		e.Back, e.Size = cBlue, 14
	case bAdd, bSaveName, bConnect, bLeave, bAsk, bShareA:
		e.Ink, e.Back = cWhite, cInk
	}
	b.Els = append(b.Els, e)
}
func (b *builder) field(id int, t string, x, y, w, h, size int, secret bool) {
	b.Els = append(b.Els, el{K: "field", ID: id, X: x, Y: y, W: w, H: h, T: t, Size: size, On: secret, Ink: cInk, Back: cWhite})
}
func (b *builder) check(id int, t string, on bool, x, y, w int) {
	b.Els = append(b.Els, el{K: "check", ID: id, X: x, Y: y, W: w, H: 36, T: t, Size: 16, Bold: 600, On: on, Ink: cInk})
}

func (a *macApp) build() scene {
	b := &builder{scene{Page: a.page, Back: cBlue}}
	W, H := a.W, a.H
	switch a.page {
	case "wall":
		b.text("Your PCs", 20, 18, 400, 34, 700, cInk)
		b.button(bAdd, "Add a PC", W-148, 20, 128, 46)
		b.button(bControl, "Control this Mac", W-358, 20, 194, 46)
		for i, d := range a.pcs {
			a.card(b, i, d)
		}
		a.options(b, H-macOptions)
	case "name":
		a.naming.mu.Lock()
		own, now := a.naming.Name, a.naming.label()
		if own == "" {
			own = a.naming.Addr
		}
		a.naming.mu.Unlock()
		b.text("What do you want to call it?", 28, 26, W-56, 34, 700, cInk)
		b.text("It calls itself "+own+". The new name only shows on this Mac.", 28, 84, W-56, 17, 400, cInk)
		b.fill(28, 128, 608, 88, cWhite)
		b.field(bNewName, now, 52, 154, 560, 38, 24, false)
		b.button(bSaveName, "Save", 28, 236, 150, 52)
		b.button(bOwnName, "Use its own name", 194, 236, 220, 52)
		b.button(bBack, "Back", 430, 236, 110, 52)
	case "add":
		a.addPage(b)
	case "share":
		a.sharePage(b)
	case "asking":
		if a.code == "" {
			b.line("Asking "+a.asked, 48, 34, W-96, 34, 700, cInk)
		} else {
			b.line("Press Allow on "+a.asked, 48, 34, W-96, 34, 700, cInk)
			b.fill(48, 100, W-96, 180, cWhite)
			b.text(spaced(a.code), 48, 124, W-96, 100, 700, cInk).Mid = true
			b.text("A question is on its screen now. Check that it shows this same number, then press Allow there.\n\nIf that PC is locked, sign in there first. You only do this once. It waits five minutes.", 48, 304, W-96, 20, 400, cInk)
		}
		b.button(bCancel, "Cancel", 48, H-80, 150, 48)
	case "big":
		a.bigPage(b)
	}
	return b.scene
}

func (a *macApp) addPage(b *builder) {
	W := a.W
	l := 420
	title := "Add a PC"
	if a.editing != nil {
		title = "Connect to " + a.editing.label() + " again"
	}
	b.text(title, 28, 26, W-56, 34, 700, cInk)
	if len(a.pcs) == 0 {
		b.button(bControl, "Control this Mac", W-222, 22, 194, 46)
	}
	t, look := "Found on your network", "Look again"
	if a.looking {
		t, look = "Looking", "Looking"
	}
	b.text(t, 28, 114, 240, 17, 700, cInk)
	b.button(bSearch, look, l-142, 104, 142, 42)
	if !a.looking && len(a.seen) == 0 {
		b.text("Nothing new yet. On your PC, open Next Room and press Let this PC be controlled, then press Look again.\n\nIf your Mac asks whether Next Room may find devices on your local network, press Allow.", 28, 164, l-28, 16, 400, cInk)
	}
	for i, f := range a.seen {
		y := 158 + i*66
		name, sub := f.name, f.addr
		if f.id == "" {
			name, sub = f.addr, "Has the older version. Open "+version+" there first"
		}
		b.fill(28, y, l-28, 58, cWhite)
		b.line(name, 44, y+7, l-60, 18, 700, cInk)
		b.line(sub, 44, y+32, l-60, 14, 400, cInk)
		b.Els = append(b.Els, el{K: "hit", ID: bFound + i, X: 28, Y: y, W: l - 28, H: 58, T: name})
	}
	x := l + 28
	b.fill(x, 104, W-x-28, 228, cWhite)
	b.text("Address", x+24, 122, 400, 15, 400, cInk)
	b.field(bAddr, a.addr, x+24, 146, W-x-76, 36, 20, false)
	b.text("Password", x+24, 206, 400, 15, 400, cInk)
	b.field(bPw, "", x+24, 230, W-x-76, 36, 20, true)
	b.check(bKeep, "Remember this PC", a.keep, x+24, 284, 260)
	b.button(bConnect, "Connect", x, 350, 170, 52)
	b.button(bAsk, "Ask to be allowed", x+186, 350, 220, 52)
	if len(a.pcs) > 0 {
		b.button(bBack, "Back", x+422, 350, 110, 52)
	}
	if a.msg != "" {
		b.fill(x, 420, W-x-28, 96, cWhite)
		b.text(a.msg, x+24, 434, W-x-76, 17, 600, cRed)
	} else {
		b.text("No password? Press Ask to be allowed, then press Allow on that PC. You only do it once.", x, 424, W-x-28, 17, 400, cInk)
	}
	if len(a.pcs) == 0 {
		a.options(b, a.H-macOptions)
	}
}

// sharePage lets other computers control this Mac.
func (a *macApp) sharePage(b *builder) {
	W := a.W
	b.text("Control this Mac", 28, 26, W-300, 34, 700, cInk)
	b.button(bBack, "Back", W-138, 22, 110, 46)
	if !a.host.on() {
		b.text("Your other computers can see this Mac's screen and use it, with nobody here. They need the password, or you press Allow on this Mac once.\n\nThis Mac then stays awake, and Next Room starts by itself when you sign in.", 28, 92, min(W-56, 760), 18, 400, cInk)
		b.button(bTurnOn, "Let this Mac be controlled", 28, 230, 280, 54)
		return
	}
	l := 440
	b.fill(28, 92, l-28, 212, cWhite)
	b.text("On your other computer, open Next Room and pick", 48, 106, l-68, 15, 400, cInk)
	b.line(myName, 48, 128, l-68, 24, 700, cInk)
	b.line(strings.Join(addresses(), "  "), 48, 160, l-68, 15, 400, cInk)
	if a.pw != "" {
		b.text("Password. Write it down, it's only shown now.", 48, 196, l-68, 15, 400, cInk)
		b.line(a.pw, 48, 218, l-68, 40, 700, cInk)
	} else {
		b.text("Password", 48, 196, l-68, 15, 400, cInk)
		b.text("It's set. Press New password if you don't have it any more.", 48, 218, l-68, 18, 600, cInk)
	}
	b.button(bNewPw, "New password", 28, 320, 190, 50)
	b.button(bTurnOff, "Turn it off", 234, 320, 160, 50)
	x := l + 28
	look, use := a.host.may()
	b.fill(x, 92, W-x-28, 116, cWhite)
	for i, m := range []struct {
		what string
		ok   bool
		id   int
	}{{"See the screen", look, bMayLook}, {"Use the mouse and keyboard", use, bMayUse}} {
		y := 92 + i*58
		b.text(m.what, x+20, y+18, 300, 17, 600, cInk)
		if m.ok {
			b.text("Allowed", W-28-120, y+18, 110, 17, 600, cInk)
		} else {
			b.button(m.id, "Allow", W-28-120, y+8, 100, 42)
		}
	}
	y := 220
	if !look || !use {
		b.text("Press Allow, then switch Next Room on in the list that opens. Once both are on, Next Room closes and opens again by itself.", x, y, W-x-28, 15, 600, cRed)
		y += 48
	}
	list, _ := allowedPCs()
	if len(list) == 0 {
		b.text("No computer gets in without the password yet. To allow one, press Ask to be allowed on it, then Allow here.", x, y, W-x-28, 15, 400, cInk)
		return
	}
	b.text("These get in without a password", x, y, W-x-28, 15, 600, cInk)
	w := (W - x - 28 - 12) / 2
	for i, p := range list {
		cx, cy := x+i%2*(w+12), y+26+i/2*44
		b.fill(cx, cy, w, 38, cWhite)
		b.line(p.Name, cx+10, cy+9, w-112, 14, 600, cInk)
		b.button(bRemove+i, "Remove", cx+w-92, cy, 92, 38)
	}
}

// watchMay keeps the page right while someone is in System Settings.
func (a *macApp) watchMay() {
	if a.page == "share" {
		a.redo()
		time.AfterFunc(time.Second, func() { a.sh.later(a.watchMay) })
	}
}

// A new password is only shown on that page. The app has to start again while it's there, so
// it's kept till the page is left.
func passwordFile() string {
	f, _ := savedFile()
	return filepath.Join(filepath.Dir(f), "new-password")
}

func keepPassword(pw string) {
	if pw == "" {
		os.Remove(passwordFile())
		return
	}
	os.WriteFile(passwordFile(), []byte(pw), 0o600)
}

func keptPassword() string {
	s, err := os.Stat(passwordFile())
	if err != nil {
		return ""
	}
	b, _ := os.ReadFile(passwordFile())
	if time.Since(s.ModTime()) > 30*time.Minute {
		keepPassword("")
		return ""
	}
	return string(b)
}

func (a *macApp) turnOn() {
	pw, err := a.host.set()
	if err == nil {
		err = a.host.start()
	}
	if err != nil {
		a.tell("It couldn't be turned on: " + err.Error())
		return
	}
	a.pw = pw
	keepPassword(pw)
	a.opts.Shares, a.opts.Quits = true, false
	a.opts.save()
	if !atLogin() {
		setAtLogin(true)
	}
	a.draw()
}

func (a *macApp) options(b *builder, y int) {
	b.check(bAtLogin, "Start when I sign in", atLogin(), 20, y+12, 190)
	b.check(bTray, "Keep running in the menu bar when I close this", !a.opts.Quits, 218, y+12, 384)
	b.check(bFresh, "Keep it up to date", !a.opts.Stays, 610, y+12, 172)
	if a.update == "" {
		a.update = updateIdle
	}
	b.button(bUpdate, a.update, a.W-212, y+9, 92, 42)
	if a.newer != "" { // there's one ready
		e := &b.Els[len(b.Els)-1]
		e.Ink, e.Back = cWhite, cInk
	}
	b.button(bQuit, "Quit", a.W-112, y+9, 92, 42)
}

func (a *macApp) place(i int) (x, y, cw, ch int) {
	cols, cw, ch := grid(len(a.pcs), a.W, a.H-84-macOptions, 20, 108)
	if cw > 560 {
		cw, ch = 560, 315
	}
	return 20 + i%cols*(cw+20), 84 + i/cols*(ch+128), cw, ch
}

// mini is a small picture, or what's wrong instead. The caller holds d.mu.
func (a *macApp) mini(b *builder, d *device, id, x, y, w, h int) {
	b.fill(x, y, w, h, cInk)
	if d.live && d.pic.px != nil && d.shown {
		pw, ph := fit(d.pic.w, d.pic.h, w, h)
		b.Els = append(b.Els, el{K: "pic", ID: id, Slot: a.slots[d], X: x + (w-pw)/2, Y: y + (h-ph)/2, W: pw, H: ph})
	} else if h > 40 {
		t := d.why
		if t == "" {
			t = "Connecting"
		}
		b.text(t, x+10, y+h/2-12, w-20, 15, 600, cWhite).Mid = true
	}
	b.Els = append(b.Els, el{K: "hit", ID: id, X: x, Y: y, W: w, H: h, T: d.label()})
}

func (a *macApp) card(b *builder, i int, d *device) {
	x, y, cw, ch := a.place(i)
	d.mu.Lock()
	defer d.mu.Unlock()
	a.mini(b, d, bCard+i, x, y, cw, ch)
	line := "Live. Press the picture to control it"
	switch {
	case d.off && d.stuck == "":
		line = "Press the picture to control it"
	case !d.live:
		line = d.why
	case d.locked:
		line = "Locked. Press the picture to sign in"
	}
	if t, _, _, _ := d.news(time.Now()); t != "" {
		line = t
	}
	b.line(d.label(), x, y+ch+5, cw-84, 18, 700, cInk)
	b.line(line, x, y+ch+29, cw-84, 14, 400, cInk)
	half := (cw - 8) / 2
	b.button(bSwitch+i, d.doing(), x, y+ch+56, half, 42)
	b.button(bForget+i, "Forget", x+cw-half, y+ch+56, half, 42)
	b.button(bRename+i, "Rename", x+cw-76, y+ch+8, 76, 40)
}

func fit(pw, ph, W, H int) (w, h int) {
	w, h = W, W*ph/max(pw, 1)
	if h > H {
		w, h = H*pw/max(ph, 1), H
	}
	return max(w, 1), max(h, 1)
}

// bigRows is the two rows of buttons over the big picture.
func (a *macApp) bigRows(b *builder) {
	W, d := a.W, a.big
	b.fill(0, 0, W, macBar, cBlue)
	line := d.why
	if d.live {
		line = d.speed()
	}
	if time.Since(a.copied) < 3*time.Second {
		line = "Copied. Paste it to me in the chat."
		a.redo()
	}
	b.button(bAll, "All PCs", 12, 9, 100, 42)
	b.line(d.label(), 126, 8, W-692, 18, 700, cInk)
	b.line(line, 126, 32, W-692, 14, 400, cInk)
	b.button(bFull, "Full screen", W-552, 9, 124, 42)
	b.button(bSend, "Send files", W-418, 9, 120, 42)
	b.button(bCopy, "Copy speed", W-288, 9, 132, 42)
	b.button(bLeave, "Disconnect", W-146, 9, 134, 42)
	sound, dark, nap := "Mute", "Screen off", "Wake"
	if d.Quiet {
		sound = "Unmute"
	}
	if s := d.screen.State; d.live && (s == off || s == black) {
		dark = "Screen on"
	}
	if d.live {
		nap = "Sleep"
	}
	for i, t := range []string{sound, dark, "Lock", nap, "Restart", "Shut down", "Start menu", "Controller"} {
		b.button([]int{bSound, bDark, bLock, bNap, bRestart, bPower, bStart, bPad}[i], t, 12+i*(macWide+8), 60, macWide, 38)
	}
	t := d.screenLine()
	if t == "" {
		t = d.deaf
	}
	if t == "" {
		t = d.padLine(int(a.padsHere.Load()))
	}
	if t != "" {
		x := 12 + 8*(macWide+8) + 4
		b.text(t, x, 62, W-x-12, 12, 600, cInk).H = 46
	}
}

func (a *macApp) bigPage(b *builder) {
	W, H, d := a.W, a.H, a.big
	d.mu.Lock()
	defer d.mu.Unlock()
	b.Back = cInk
	top := macBar
	if a.full {
		top = a.notch
		a.barRow(b)
	} else {
		a.bigRows(b)
	}
	foot := 0
	text, part, first, second := d.news(time.Now())
	if text != "" {
		foot = macStrip
		H -= foot
		b.fill(0, H, W, foot, cWhite)
		wd := W - 28
		right := W - 12
		for _, s := range []struct {
			id int
			t  string
		}{{bShareB, second}, {bShareA, first}} {
			if s.t != "" {
				b.button(s.id, s.t, right-150, H+9, 150, 40)
				right -= 160
				wd -= 160
			}
		}
		y := H + 18
		if part >= 0 {
			y = H + 9
			b.fill(14, H+37, wd, 10, cGrey)
			b.fill(14, H+37, int(float64(wd)*min(part, 1)), 10, cOrange)
		}
		b.line(text, 14, y, wd, 16, 700, cInk)
	}
	side := 0
	if n := len(a.pcs) - 1; n > 0 && !a.full {
		cw := min(max(((H-macBar-10)/n-38)*16/9, 60), 220)
		side = cw + 20
		ch := cw*9/16 + 28
		order, _ := sideOrder(a.pcs, d)
		for k, i := range order {
			o := a.pcs[i]
			x, y := W-cw-10, macBar+10+k*(ch+10)
			o.mu.Lock()
			a.mini(b, o, bSide+i, x, y, cw, ch-28)
			b.fill(x, y+ch-28, cw, 28, cWhite)
			b.line(o.label(), x+8, y+ch-23, cw-16, 13, 700, cInk)
			o.mu.Unlock()
		}
	}
	pw, ph := W-side, H-top
	if !d.live || d.pic.px == nil || !d.shown {
		t := d.why
		if t == "" {
			t = "Connecting"
		}
		b.text(t, 0, top+ph/2-20, pw, 24, 700, cWhite).Mid = true
		return
	}
	w, h := fit(d.pic.w, d.pic.h, pw, ph)
	x, y := (pw-w)/2, top+(ph-h)/2
	b.Shape = int(d.shape)
	b.Els = append(b.Els, el{K: "pic", ID: bBig, Slot: a.slots[d], X: x, Y: y, W: w, H: h})
	if d.guest {
		b.Els = append(b.Els, el{K: "arrow", X: x + d.px*w/65536, Y: y + d.py*h/65536, W: 24, H: 24})
	}
}

// ---- What the presses do.

func (a *macApp) press(id int) {
	switch {
	case id >= bSide && id < bSide+len(a.pcs):
		a.open(a.pcs[id-bSide])
		return
	case id >= bRename && id < bRename+len(a.pcs):
		a.naming = a.pcs[id-bRename]
		a.show("name")
		return
	case id >= bForget && id < bForget+len(a.pcs):
		a.forget(a.pcs[id-bForget])
		return
	case id >= bSwitch && id < bSwitch+len(a.pcs):
		a.flip(a.pcs[id-bSwitch])
		return
	case id >= bCard && id < bCard+len(a.pcs):
		d := a.pcs[id-bCard]
		d.mu.Lock()
		stuck := d.stuck != ""
		d.mu.Unlock()
		if stuck {
			a.flip(d)
		} else {
			a.open(d)
		}
		return
	case id >= bFound && id < bFound+len(a.seen):
		a.addr = a.seen[id-bFound].addr
		a.show("add")
		return
	}
	d := a.big
	if id >= bRemove && id < bRemove+maxAllow {
		if l, _ := allowedPCs(); id-bRemove < len(l) {
			disallow(l[id-bRemove].ID)
		}
		a.draw()
		return
	}
	switch id {
	case bControl:
		a.pw = ""
		a.show("share")
		a.watchMay()
	case bTurnOn:
		a.turnOn()
	case bNewPw:
		a.sh.ask("Make a new password?\n\nThe old one stops working. Computers you've allowed still get in.", "New password", "Cancel", func(ok bool) {
			if ok {
				a.host.stop()
				a.turnOn()
			}
		})
	case bTurnOff:
		a.host.stop()
		a.pw, a.opts.Shares = "", false
		keepPassword("")
		a.opts.save()
		a.draw()
	case bMayLook, bMayUse:
		a.host.askMay(id == bMayLook)
	case bAdd:
		a.editing, a.msg, a.addr = nil, "", ""
		a.search()
		a.show("add")
	case bSearch:
		a.addr = a.sh.value(bAddr)
		a.search()
	case bKeep:
		a.keep = !a.keep
		a.redo()
	case bConnect:
		a.connect()
	case bAsk:
		a.askThere()
	case bCancel:
		if a.stop != nil {
			close(a.stop)
			a.stop = nil
		}
		a.show("add")
	case bBack, bAll:
		a.msg, a.pw = "", ""
		keepPassword("")
		if len(a.pcs) == 0 {
			a.show("add")
		} else {
			a.show("wall")
		}
	case bSaveName, bOwnName:
		name := a.sh.value(bNewName)
		if id == bOwnName {
			name = ""
		}
		a.naming.call(name)
		a.show("wall")
	case bAtLogin:
		if err := setAtLogin(!atLogin()); err != nil {
			a.tell("Your Mac didn't allow that: " + err.Error())
		}
		a.draw()
	case bTray:
		a.opts.Quits = !a.opts.Quits
		a.opts.save()
		a.draw()
	case bFresh:
		a.opts.Stays = !a.opts.Stays
		a.stays.Store(a.opts.Stays)
		a.opts.save()
		if !a.opts.Stays && a.upd != nil {
			a.upd.hurry()
		}
		a.draw()
	case bUpdate:
		a.pressUpdate()
	case bQuit:
		a.leave()
	}
	if d == nil {
		return
	}
	switch id {
	case bLeave:
		a.flip(d)
		a.show("wall")
	case bCopy:
		d.mu.Lock()
		s := d.report(time.Now())
		d.mu.Unlock()
		if a.sh.write(clip{clipText: toWide(s)}) == nil {
			a.copied = time.Now()
		}
		a.redo()
	case bSend:
		a.release()
		a.sh.pick("Send to "+d.label()+"'s desktop", func(p []string) {
			if len(p) > 0 {
				d.add(sending(toDesktop, p))
			}
		})
	case bSound:
		if !d.flipSound() {
			a.tooOld(d)
		}
		a.redo()
	case bDark:
		if !d.flipScreen() {
			a.tooOld(d)
		}
		a.redo()
	case bLock:
		d.send(cLock, nil)
	case bFull:
		a.setFull()
	case bUnfull:
		a.unfull()
		a.show("big")
	case bAltTab:
		a.opts.AltTab = !a.opts.AltTab
		a.opts.save()
		a.holdOn()
		a.draw()
	case bStart:
		d.send(cKey, append(u16(0x5B, 0x5B), 1, 0))
		d.send(cKey, append(u16(0x5B, 0x5B), 1, 1))
	case bNap:
		a.nap(d)
	case bRestart, bPower:
		a.restart(d, id == bRestart)
	case bPad:
		a.askPads(d)
	case bShareA, bShareB:
		a.pressShare(d, id == bShareB)
	}
}

func (a *macApp) open(d *device) {
	a.release()
	d.mu.Lock()
	off := d.off
	d.mu.Unlock()
	if off {
		d.join()
	}
	a.big = d
	a.show("big")
	a.give(d, false)
}

func (a *macApp) flip(d *device) {
	d.mu.Lock()
	stuck, why, wake, off := d.stuck, d.why, d.canWake(), d.off
	addr := d.Addr
	d.mu.Unlock()
	switch {
	case stuck != "":
		a.editing, a.trying, a.msg, a.addr = d, nil, why, addr
		a.search()
		a.show("add")
		return
	case wake && a.page == "wall":
		d.wakeUp()
	case off:
		d.join()
	default:
		d.leave()
	}
	a.redo()
}

func (a *macApp) forget(d *device) {
	a.sh.ask("Forget "+d.label()+"?\n\nTo add it again you'd need its password, or someone there to press Allow.", "Forget", "Keep it", func(yes bool) {
		i := slices.Index(a.pcs, d)
		if !yes || i < 0 {
			return
		}
		a.drop(i, d)
		save(a.pcs)
		if len(a.pcs) == 0 {
			a.press(bAdd)
		} else {
			a.show("wall")
		}
	})
}

func (a *macApp) search() {
	if a.looking {
		return
	}
	a.looking = true
	a.redo()
	go func() {
		list := recent(5 * time.Second)
		a.sh.later(func() {
			a.looking, a.seen = false, nil
			for _, f := range list {
				known := false
				for _, d := range a.pcs {
					known = known || d != a.editing && (f.id != "" && d.ID == f.id || f.id == "" && d.Addr == f.addr)
				}
				if !known && len(a.seen) < macFound {
					a.seen = append(a.seen, f)
				}
			}
			if a.page == "add" {
				a.addr = a.sh.value(bAddr)
			}
			a.redo()
		})
	}()
}

// lookUp turns a name on the list into its address.
func (a *macApp) lookUp(s string) (addr, name string) {
	addr, name = strings.TrimSpace(s), strings.TrimSpace(s)
	for _, f := range a.seen {
		if strings.EqualFold(f.name, addr) || f.addr == addr {
			addr = f.addr
			if f.name != "" {
				name = f.name
			}
			break
		}
	}
	return
}

func (a *macApp) connect() {
	addr, _ := a.lookUp(a.sh.value(bAddr))
	pw := strings.TrimSpace(a.sh.value(bPw))
	a.addr = addr
	if addr == "" || tidy(pw) == "" {
		a.msg = "Pick a PC or type its address, then type its password or press Ask to be allowed."
		a.redo()
		return
	}
	a.use(addr, pw)
}

func (a *macApp) use(addr, pw string) {
	d := a.editing
	for _, o := range a.pcs {
		if d == nil && o.Addr == addr {
			d = o
		}
	}
	a.msg = ""
	if d != nil {
		d.set(func() { d.Addr, d.Password, d.stuck, d.off, d.why = addr, pw, "", false, "Connecting" })
		a.editing = d
		d.hangUp()
	} else {
		d = a.tie(newDevice(addr, pw))
		d.Keep = a.keep
		a.pcs = append(a.pcs, d)
		a.trying, a.editing = d, nil
		go d.run()
	}
	a.open(d)
}

// askThere has the other PC show its Allow pop-up, and connects once someone presses it.
func (a *macApp) askThere() {
	addr, name := a.lookUp(a.sh.value(bAddr))
	a.addr = addr
	if addr == "" {
		a.msg = "Pick a PC or type its address first."
		a.redo()
		return
	}
	stop := make(chan struct{})
	a.asked, a.code, a.msg, a.stop = name, "", "", stop
	a.show("asking")
	tell := func(f func()) { // unless it was cancelled
		a.sh.later(func() {
			if a.stop == stop {
				f()
			}
		})
	}
	go func() {
		key, err := askToAllow(addr, myName, func(code, name string) {
			tell(func() {
				a.code = code
				if name != "" {
					a.asked = name
				}
				a.draw()
			})
		}, stop)
		tell(func() {
			a.stop = nil
			if err != nil {
				a.msg = whyNot(err, a.asked)
				a.show("add")
				return
			}
			a.use(addr, key)
		})
	}()
}

func (a *macApp) tooOld(d *device) {
	d.mu.Lock()
	t, live := d.label()+" isn't connected right now.", d.live
	if live {
		t = "Open Next Room " + version + " on " + d.label() + " first. It has an older version."
	}
	d.mu.Unlock()
	a.tell(t)
}

func (a *macApp) restart(d *device, again bool) {
	a.release()
	d.mu.Lock()
	can, n := d.live && d.screen.State != "", d.label()
	d.mu.Unlock()
	if !can {
		a.tooOld(d)
		return
	}
	t, yes := "Shut down "+n+"?\n\nAnything that isn't saved there could be lost. To start it again, someone will probably have to press its power button.", "Shut down"
	if again {
		t, yes = "Restart "+n+"?\n\nAnything that isn't saved there could be lost. It connects again by itself once it's back.", "Restart"
	}
	a.sh.ask(t, yes, "Cancel", func(ok bool) {
		if ok {
			d.restart(again)
		}
	})
}

func (a *macApp) nap(d *device) {
	a.release()
	d.mu.Lock()
	live, known := d.live, len(d.waker.Macs) > 0
	ask, can := d.sleepAsk()
	d.mu.Unlock()
	switch {
	case live && can:
		a.sh.ask(ask, "Sleep", "Cancel", func(ok bool) {
			if ok {
				d.rest()
			}
		})
	case live:
		a.tell(ask)
	case known:
		d.wakeUp()
	default:
		a.tell(d.label() + " has to connect once with Next Room " + version + " on it before it can be woken from here.")
	}
}

func (a *macApp) askPads(d *device) {
	a.release()
	d.mu.Lock()
	old := !d.live || d.pad.State == ""
	t, ask := d.padAsk(int(a.padsHere.Load()))
	d.mu.Unlock()
	switch {
	case old:
		a.tooOld(d)
	case !ask:
		a.tell(strings.ReplaceAll(t, "into this PC", "into this Mac"))
	default:
		a.sh.ask(t, "Set up", "Cancel", func(ok bool) {
			if ok {
				d.send(cPadSet, nil)
			}
		})
	}
}

// ---- Files and the clipboard.

func (a *macApp) pressShare(d *device, second bool) {
	d.mu.Lock()
	j, o := d.job, d.offer
	_, _, x, y := d.news(time.Now())
	label := x
	if second {
		label = y
	}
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
		a.bring(d, *o)
	case label == "Open folder" && j != nil && j.folder != "":
		a.sh.reveal(j.folder)
	}
	a.redo()
}

// dropped sends files to the PC whose picture they were dropped on.
func (a *macApp) dropped(x, y int, paths []string) {
	d := a.big
	for _, e := range a.build().Els {
		if e.K == "hit" && x >= e.X && y >= e.Y && x < e.X+e.W && y < e.Y+e.H {
			if i := e.ID - bCard; i >= 0 && i < len(a.pcs) {
				d = a.pcs[i]
			}
			if i := e.ID - bSide; i >= 0 && i < len(a.pcs) {
				d = a.pcs[i]
			}
		}
	}
	if d == nil || len(paths) == 0 {
		return
	}
	d.mu.Lock()
	live := d.live
	d.mu.Unlock()
	if !live {
		a.tell(d.label() + " isn't connected right now, so nothing was sent.")
		return
	}
	d.add(sending(toDesktop, paths))
}

// give makes sure that PC has what's on this clipboard, like the Windows one does.
func (a *macApp) give(d *device, press bool) (wait bool) {
	seq := a.sh.seq()
	d.mu.Lock()
	same := !d.share || !d.live || d.clipSeq == seq
	d.mu.Unlock()
	if same {
		return false
	}
	c := a.sh.read()
	if (len(c.files) > 0 || c.secret) && !press {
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
		a.release()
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

func (a *macApp) received(d *device, kind byte, b []byte) {
	known := func() { d.mu.Lock(); d.clipSeq = a.sh.seq(); d.mu.Unlock() }
	switch kind {
	case mWaker:
		if n, ok := readWaker(b); ok && n.Why != "" {
			a.sh.later(func() { a.tell(d.label() + " couldn't go to sleep: " + n.Why) })
		}
	case mShare:
		a.sh.later(func() {
			if a.big == d {
				a.give(d, false)
			}
		})
	case mClip:
		c, err := unpackClip(b)
		if err != nil || len(c) == 0 {
			return
		}
		a.sh.later(func() {
			if a.big == d && a.sh.write(c) == nil {
				known()
				d.mu.Lock()
				d.offer = nil
				d.mu.Unlock()
			}
		})
	case mOffer:
		o, ok := readOffer(b)
		if !ok {
			return
		}
		a.sh.later(func() {
			d.mu.Lock()
			old := d.job
			d.offer = &o
			d.mu.Unlock()
			if old != nil && old.kind == fromThere {
				old.cancel() // something newer was copied
			}
			if o.Size <= autoBring {
				a.bring(d, o)
			}
			a.redo()
		})
	}
}

func (a *macApp) bring(d *device, o offer) {
	d.mu.Lock()
	d.offer = nil
	d.mu.Unlock()
	j := bringing(o)
	j.after = func(j *job, got arrived) {
		j.folder = filepath.Dir(got.roots[0])
		a.sh.later(func() {
			if a.sh.writeFiles(got.roots) == nil {
				d.mu.Lock()
				d.clipSeq = a.sh.seq()
				d.mu.Unlock()
			}
		})
	}
	d.add(j)
}

// ---- Keys and the mouse, for the PC in the big picture.

func (a *macApp) sendKey(k winKey, up bool) {
	if a.big != nil {
		a.big.send(cKey, append(u16(k.vk, k.scan), byte(k.ext), b2i(up)))
	}
}

func (a *macApp) release() {
	for c, k := range a.held {
		a.sendKey(k, true)
		delete(a.held, c)
	}
	a.eaten = 0
}

func (a *macApp) holding(vk int) bool {
	for _, k := range a.held {
		if k.vk == vk {
			return true
		}
	}
	return false
}

func (a *macApp) key(code int, down bool) {
	k, ok := macKeys[code]
	if a.page != "big" || a.big == nil || !ok {
		return
	}
	if k.vk == a.eaten { // the rest of a paste that's waiting for its files
		if !down {
			a.eaten = 0
		}
		return
	}
	was, again := a.held[code]
	if down && !again && k.vk == 'V' && a.holding(0x11) && !a.holding(0x10) && !a.holding(0x12) && a.give(a.big, true) {
		a.eaten = k.vk // it's pressed there once they've arrived
		return
	}
	if was, ok := a.held[55]; a.full && down && code == 48 && ok && was.vk == 0x11 { // Command+Tab is Alt+Tab there
		a.sendKey(was, true)
		a.held[55] = winKey{0x12, 0x38, 0}
		a.sendKey(a.held[55], false)
	}
	if down {
		a.held[code] = k
	} else {
		if !again {
			return
		}
		k = was // it may have become another one
		delete(a.held, code)
	}
	a.sendKey(k, !down)
}

// modifiers is told which of the keys like Shift are down, by their own numbers.
func (a *macApp) modifiers(down map[int]bool) {
	for _, c := range []int{54, 55, 56, 58, 59, 60, 61, 62} {
		if _, was := a.held[c]; was != down[c] {
			a.key(c, down[c])
		}
	}
}

// caps is Caps Lock, which a Mac only says has changed.
func (a *macApp) caps() { a.key(57, true); a.key(57, false) }

// mouse is told where on the picture, from 0 to 65535. button is -1 when it only moved.
func (a *macApp) mouse(x, y, button int, down bool) {
	if a.big == nil {
		return
	}
	at := func(v int) int { return min(max(v, 0), 65535) }
	a.big.send(cMove, u16(at(x), at(y)))
	if button == 0 && down { // Control and a click is a right click on a Mac
		a.asRight = false
		for _, c := range []int{59, 62} {
			if k, ok := a.held[c]; ok {
				a.asRight = true
				a.sendKey(k, true)
				delete(a.held, c)
			}
		}
	}
	if button == 0 && a.asRight {
		button = 1
	}
	if button >= 0 && button < 3 {
		a.big.send(cButton, []byte{byte(button), b2i(down)})
	}
}

func (a *macApp) wheel(n int) {
	if a.big != nil && n != 0 {
		a.big.send(cWheel, u16(min(max(n, -3000), 3000)))
	}
}

func (a *macApp) focus(on bool) {
	if !on {
		a.release()
	} else if a.big != nil {
		a.give(a.big, false)
	}
}

// ---- Closing, the menu bar and quitting.

func (a *macApp) close() {
	if a.opts.Quits {
		a.leave()
		return
	}
	a.release()
	a.unfull()
	a.hidden = true
	a.away.Store(true)
	for _, d := range a.pcs {
		d.leave()
	}
	if a.page == "big" {
		a.show("wall")
	}
	a.sh.appear(false)
	if !a.opts.Told {
		a.opts.Told = true
		a.opts.save()
		a.sh.notify("Next Room is still running", "It's up in the menu bar. Click its icon to open it again or quit.")
	}
}

func (a *macApp) reopen() {
	a.hidden = false
	a.away.Store(false)
	a.sh.appear(true)
	a.last = ""
	a.draw()
}

func (a *macApp) minimized(on bool) {
	if a.big != nil {
		a.big.view(!on)
	}
}

func (a *macApp) leave() {
	for _, d := range a.pcs {
		d.mu.Lock()
		busy := d.working
		d.mu.Unlock()
		if busy {
			a.sh.ask("Files are still on their way to or from "+d.label()+".\n\nQuit and stop them?", "Quit", "Keep going", func(ok bool) {
				if ok {
					a.release()
					a.sh.quit()
				}
			})
			return
		}
	}
	a.release()
	a.sh.quit()
}

// ---- Starting at sign-in, with the small file macOS looks for.

const loginLabel = "com.michaelgaga.nextroom"

func loginFile() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Library", "LaunchAgents", loginLabel+".plist")
}

func atLogin() bool { _, err := os.Stat(loginFile()); return err == nil }

func setAtLogin(on bool) error {
	f := loginFile()
	if !on {
		return os.Remove(f)
	}
	me, err := os.Executable()
	if err != nil {
		return err
	}
	if strings.ContainsAny(me, "<>&") {
		return errors.New("Next Room is in a folder with a name it can't use")
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	return os.WriteFile(f, []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>--tray</string></array>
<key>RunAtLoad</key><true/>
<key>ProcessType</key><string>Interactive</string>
<key>LimitLoadToSessionType</key><string>Aqua</string>
</dict></plist>
`, loginLabel, me)), 0o644)
}

// hurryUpdate looks for a new version now, because another computer has it.
func (a *macApp) hurryUpdate() {
	if a.upd != nil {
		a.upd.hurry()
	}
}

// ---- The Update button.

func (a *macApp) pressUpdate() {
	switch {
	case a.pressed.Swap(true): // already at it
	case a.upd == nil:
		a.pressed.Store(false)
		a.tell(lookedFor(nil))
	case a.newer != "":
		a.update = updateGoes
	default:
		a.update = updateLooks
		a.upd.hurry()
	}
	a.draw()
}

// lookedForUpdates is told when there was nothing to put in.
func (a *macApp) lookedForUpdates(err error) {
	if a.pressed.Swap(false) {
		a.sh.later(func() {
			a.update = updateIdle
			a.redo()
			a.tell(lookedFor(err))
		})
	}
}

func (a *macApp) offer(r release) {
	a.sh.later(func() {
		a.newer = r.Version
		if a.pressed.Load() {
			a.update = updateGoes
		}
		a.redo()
	})
}
