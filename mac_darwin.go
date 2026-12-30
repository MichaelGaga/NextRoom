package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -O2 -mmacosx-version-min=13.0 -Wno-deprecated-declarations
#cgo LDFLAGS: -framework Cocoa -framework Carbon -framework Metal -framework QuartzCore -framework AudioToolbox -framework GameController -framework CoreHaptics -mmacosx-version-min=13.0
#include <stdlib.h>
#include "mac_darwin.h"
#include "host_darwin.h"
*/
import "C"

import (
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

func init() { runtime.LockOSThread() } // the first thread has to be the one with the window

var mac *macApp

func main() {
	for _, a := range os.Args[1:] {
		switch a {
		case "--version":
			fmt.Println(version)
			return
		case "--may":
			fmt.Println(int(C.nrhMay()))
			return
		case "--tray":
			startHidden = true
		}
	}
	C.nrRun()
}

var startHidden bool

//export goReady
func goReady() {
	if moveIn() {
		return
	}
	if n, err := os.Hostname(); err == nil {
		myName = strings.TrimSuffix(n, ".local")
	}
	pasteHere = "Command+V anywhere on this Mac"
	diskSpace = func(dir string) uint64 {
		var s syscall.Statfs_t
		if syscall.Statfs(dir, &s) != nil {
			return 1 << 62
		}
		return s.Bavail * uint64(s.Bsize)
	}
	go tidyUp(os.TempDir())
	mac = newMacApp(macShell{})
	mac.host = newMacHost()
	var w, h C.int
	C.nrSize(&w, &h) // it can open at the size it had last time
	mac.W, mac.H = int(w), int(h)
	mac.hidden = startHidden
	mac.begin()
	if !startHidden {
		C.nrAppear(1)
	}
	go (&ears{who: mac.bigNow.Load, speak: playMac}).run()
	p := &padDesk{from: macPads{}, who: func() (*device, bool) { return mac.bigNow.Load(), C.nrFront() != 0 },
		news: func(n int) { mac.padsHere.Store(int32(n)); mac.sh.later(mac.redo) }}
	go p.run()
	mac.startUpdates()
}

// ---- Everything the window asks for.

type macShell struct{}

var doing struct {
	sync.Mutex
	n     int
	do    map[int]func()
	then  map[int]func(bool)
	files map[int]func([]string)
}

func (macShell) later(f func()) {
	doing.Lock()
	if doing.do == nil {
		doing.do = map[int]func(){}
	}
	doing.n++
	n := doing.n
	doing.do[n] = f
	doing.Unlock()
	C.nrLater(C.int(n))
}

//export goDo
func goDo(n C.int) {
	doing.Lock()
	f := doing.do[int(n)]
	delete(doing.do, int(n))
	doing.Unlock()
	if f != nil {
		f()
	}
}

func (macShell) scene(b []byte) { C.nrScene(unsafe.Pointer(&b[0]), C.int(len(b))) }

func (macShell) picture(slot int, c *canvas, r image.Rectangle) {
	C.nrPicture(C.int(slot), C.int(c.w), C.int(c.h), unsafe.Pointer(&c.px[0]), C.int(r.Min.X), C.int(r.Min.Y), C.int(r.Dx()), C.int(r.Dy()))
}

func taken(p *C.char) string {
	if p == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(p))
	return C.GoString(p)
}

func (macShell) value(id int) string { return taken(C.nrValue(C.int(id))) }

// lent gives f C's copies of some words.
func lent(f func(p []*C.char), words ...string) {
	var p []*C.char
	for _, s := range words {
		p = append(p, C.CString(strings.ReplaceAll(s, "\x00", "")))
	}
	f(p)
	for _, c := range p {
		C.free(unsafe.Pointer(c))
	}
}

func (macShell) ask(text, yes, no string, then func(bool)) {
	doing.Lock()
	if doing.then == nil {
		doing.then = map[int]func(bool){}
	}
	doing.n++
	n := doing.n
	doing.then[n] = then
	doing.Unlock()
	lent(func(p []*C.char) { C.nrAsk(p[0], p[1], p[2], C.int(n)) }, text, yes, no)
}

//export goAnswer
func goAnswer(n, yes C.int) {
	doing.Lock()
	f := doing.then[int(n)]
	delete(doing.then, int(n))
	doing.Unlock()
	if f != nil {
		f(yes != 0)
	}
}

func (macShell) seq() uint32 { return uint32(C.nrSeq()) }

func (macShell) read() (c copied) {
	c.seq, c.secret = uint32(C.nrSeq()), C.nrClipSecret() != 0
	if s := taken(C.nrClipFiles()); s != "" {
		json.Unmarshal([]byte(s), &c.files)
		return
	}
	c.clip = clip{}
	if s := taken(C.nrClipString(0)); s != "" {
		c.clip[clipText] = toWide(toWindowsLines(s))
		if h := taken(C.nrClipString(1)); h != "" {
			c.clip[clipHTML] = toWindowsHTML(h)
		}
		return
	}
	var n C.int
	if p := C.nrClipPNG(&n); p != nil {
		if d := pngToDIB(C.GoBytes(p, n)); d != nil {
			c.clip[clipDIB] = d
		}
		C.free(p)
	}
	return
}

func (macShell) write(c clip) error {
	html, _ := fromWindowsHTML(c[clipHTML])
	png := dibToPNG(c[clipDIB])
	ok := C.int(0)
	lent(func(p []*C.char) {
		var b unsafe.Pointer
		if len(png) > 0 {
			b = unsafe.Pointer(&png[0])
		}
		ok = C.nrClipWrite(p[0], p[1], b, C.int(len(png)))
	}, toMacLines(fromWide(c[clipText])), html)
	if ok == 0 {
		return errClip
	}
	return nil
}

func (macShell) writeFiles(paths []string) error {
	b, _ := json.Marshal(paths)
	ok := C.int(0)
	lent(func(p []*C.char) { ok = C.nrClipWriteFiles(p[0]) }, string(b))
	if ok == 0 {
		return errClip
	}
	return nil
}

func (macShell) pick(title string, then func([]string)) {
	doing.Lock()
	if doing.files == nil {
		doing.files = map[int]func([]string){}
	}
	doing.n++
	n := doing.n
	doing.files[n] = then
	doing.Unlock()
	lent(func(p []*C.char) { C.nrPick(p[0], C.int(n)) }, title)
}

//export goPicked
func goPicked(n C.int, paths *C.char) {
	doing.Lock()
	f := doing.files[int(n)]
	delete(doing.files, int(n))
	doing.Unlock()
	var l []string
	json.Unmarshal([]byte(C.GoString(paths)), &l)
	if f != nil {
		f(l)
	}
}

func (macShell) reveal(dir string) { lent(func(p []*C.char) { C.nrReveal(p[0]) }, dir) }
func (macShell) appear(on bool)    { C.nrAppear(C.int(b2i(on))) }
func (macShell) front() bool       { return C.nrFront() != 0 }
func (macShell) full(on bool) int  { return int(C.nrFull(C.int(b2i(on)))) }
func (macShell) hold(on bool)      { C.nrHold(C.int(b2i(on))) }
func (macShell) notify(title, text string) {
	lent(func(p []*C.char) { C.nrNotify(p[0], p[1]) }, title, text)
}
func (macShell) quit() { C.nrQuit() }

// ---- What happened in the window.

//export goPress
func goPress(id C.int) { mac.press(int(id)) }

//export goEnter
func goEnter() {
	switch mac.page {
	case "add":
		mac.press(bConnect)
	case "name":
		mac.press(bSaveName)
	}
}

//export goEscape
func goEscape() {
	if mac.page == "name" || mac.page == "add" && len(mac.pcs) > 0 {
		mac.press(bBack)
	}
}

//export goResize
func goResize(w, h C.int) {
	if mac != nil {
		mac.resize(int(w), int(h))
	}
}

//export goKey
func goKey(code, down C.int) { mac.key(int(code), down != 0) }

//export goCaps
func goCaps() { mac.caps() }

//export goModifiers
func goModifiers(bits C.uint) {
	down := map[int]bool{}
	for i, c := range []int{54, 55, 56, 58, 59, 60, 61, 62} {
		down[c] = bits>>i&1 != 0
	}
	mac.modifiers(down)
}

//export goMouse
func goMouse(x, y, button, down C.int) { mac.mouse(int(x), int(y), int(button), down != 0) }

//export goWheel
func goWheel(n C.int) { mac.wheel(int(n)) }

//export goDrop
func goDrop(x, y C.int, paths *C.char) {
	var l []string
	json.Unmarshal([]byte(C.GoString(paths)), &l)
	mac.dropped(int(x), int(y), l)
}

//export goFocus
func goFocus(on C.int) {
	if mac != nil {
		mac.focus(on != 0)
	}
}

//export goClose
func goClose() { mac.close() }

//export goFull
func goFull(x, y, front, busy C.int) { mac.watchFull(int(x), int(y), front != 0, busy != 0) }

//export goReopen
func goReopen() {
	if mac != nil {
		mac.reopen()
	}
}

//export goMinimized
func goMinimized(on C.int) { mac.minimized(on != 0) }

//export goAtLogin
func goAtLogin() C.int { return C.int(b2i(atLogin())) }

// ---- Controllers and sound.

type macPads struct{}

func (macPads) read(slot int) (r padReport, ok bool) {
	return r, C.nrPad(C.int(slot), (*C.uint8_t)(unsafe.Pointer(&r[0]))) != 0
}
func (macPads) rumble(slot int, large, small byte) {
	C.nrPadRumble(C.int(slot), C.int(large), C.int(small))
}

var filling struct {
	sync.Mutex
	fill func([]int16)
}

//export goFill
func goFill(p unsafe.Pointer, frames C.int) {
	out := unsafe.Slice((*int16)(p), 2*int(frames))
	filling.Lock()
	defer filling.Unlock()
	if filling.fill != nil {
		filling.fill(out)
	} else {
		clear(out)
	}
}

func playMac(fill func([]int16), stop <-chan struct{}) error {
	filling.Lock()
	filling.fill = fill
	filling.Unlock()
	defer func() { filling.Lock(); filling.fill = nil; filling.Unlock() }()
	if e := C.nrSoundStart(); e != 0 {
		return fmt.Errorf("sound: %d", int(e))
	}
	<-stop
	C.nrSoundStop()
	return nil
}

// ---- Where the app lives, and new versions of it.

const inApplications = "/Applications/Next Room.app"

// bundle is the folder that is this app.
func bundle() (string, error) {
	me, err := os.Executable()
	if err != nil {
		return "", err
	}
	for d := me; len(d) > 1; d = filepath.Dir(d) {
		if strings.HasSuffix(d, ".app") {
			return d, nil
		}
	}
	return "", errors.New("it isn't running as an app")
}

func tool(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %s", filepath.Base(name), strings.TrimSpace(string(out)+" "+err.Error()))
	}
	return nil
}

// moveIn offers to put the app where it can keep itself up to date. It says whether this
// copy has to wait for the answer.
func moveIn() bool {
	from, err := bundle()
	if err != nil || strings.HasPrefix(from, "/Applications/") || os.Getenv("NRT_STAY") != "" {
		return false
	}
	macShell{}.ask("Move Next Room to your Applications folder?\n\nIt has to be there to keep itself up to date and to start when you sign in.", "Move it", "Not now", func(yes bool) {
		if yes {
			err := swapApp(from, inApplications)
			if err == nil {
				err = startAgain(inApplications, "")
			}
			if err == nil {
				os.Exit(0)
			}
			macShell{}.ask("It couldn't be moved: "+err.Error()+"\n\nDrag Next Room to Applications yourself, then open it there.", "OK", "", func(bool) { os.Exit(0) })
			return
		}
		os.Setenv("NRT_STAY", "1")
		goReady()
	})
	return true
}

// swapApp puts a whole copy beside the old app first, so there's always one that works.
func swapApp(from, to string) error {
	next, old := to+".new", to+".old"
	os.RemoveAll(next)
	if err := tool("/usr/bin/ditto", "--noqtn", from, next); err != nil {
		os.RemoveAll(next)
		return err
	}
	os.RemoveAll(old)
	had := os.Rename(to, old) == nil
	if err := os.Rename(next, to); err != nil {
		if had {
			os.Rename(old, to)
		}
		os.RemoveAll(next)
		return err
	}
	os.RemoveAll(old)
	return nil
}

// startAgain opens the app once this one is gone.
func startAgain(app, arg string) error {
	c := exec.Command("/bin/sh", "-c", `while kill -0 "$1" 2>/dev/null; do sleep 0.1; done; if [ -n "$3" ]; then open "$2" --args "$3"; else open "$2"; fi`, "sh", fmt.Sprint(os.Getpid()), app, arg)
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return c.Start()
}

// restartApp opens this same app again, the way it is now.
func (a *macApp) restartApp() {
	at, err := bundle()
	if err != nil {
		return
	}
	how := ""
	if a.away.Load() {
		how = "--tray"
	}
	if err := startAgain(at, how); err != nil {
		logf("starting again: %v", err)
		return
	}
	a.sh.later(a.sh.quit)
}

func (a *macApp) startUpdates() {
	a.upd = &looker{poke: make(chan struct{}, 1), first: lookFirst, every: lookEvery, check: 2 * time.Second,
		file: func() string { f, _ := optionsFile(); return filepath.Join(filepath.Dir(f), "NextRoom-Mac.zip") },
		skip: func(string) bool { return a.stays.Load() && !a.pressed.Load() }, log: logf,
		none:  a.lookedForUpdates,
		found: a.offer,
		ready: func() bool {
			if a.pressed.Load() {
				return true
			}
			if !a.away.Load() || a.stays.Load() || len(everyone())+len(filingNow()) > 0 {
				return false
			}
			free := make(chan bool, 1)
			a.sh.later(func() {
				for _, d := range a.pcs {
					d.mu.Lock()
					busy := d.working
					d.mu.Unlock()
					if busy {
						free <- false
						return
					}
				}
				free <- true
			})
			return <-free
		},
		put: func(r release, file string) error {
			err := a.putIn(r, file)
			if a.pressed.Swap(false) && err != nil {
				a.sh.later(func() {
					a.update = updateIdle
					a.redo()
					a.tell("The update didn't go in: " + err.Error())
				})
			}
			return err
		}}
	go a.upd.run()
}

// putIn swaps this app for the new one, once the new one has shown that it runs here.
func (a *macApp) putIn(r release, file string) error {
	at, err := bundle()
	if err != nil {
		return err
	}
	if strings.Contains(at, "/AppTranslocation/") {
		return errors.New("move Next Room to your Applications folder first")
	}
	dir, err := os.MkdirTemp("", "next-room-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := tool("/usr/bin/ditto", "-xk", file, dir); err != nil {
		return err
	}
	app := filepath.Join(dir, "Next Room.app")
	out, err := exec.Command(filepath.Join(app, "Contents/MacOS/NextRoom"), "--version").Output()
	if err != nil || strings.TrimSpace(string(out)) != r.Version {
		return errors.New("the new version doesn't run on this Mac")
	}
	if err := swapApp(app, at); err != nil {
		return err
	}
	a.restartApp()
	time.Sleep(10 * time.Second)
	return nil
}
