package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// ---- The part that lets this PC be controlled. It updates itself while nobody is
// controlling it, checks that it still answers, and goes back to the old one if it doesn't.

func updateFile() string { return filepath.Join(secretDir(), "NextRoom.exe") } // only Windows and administrators can write here
func triedFile() string  { return filepath.Join(secretDir(), "tried.txt") }

// tries is how often a version was put in here without working.
func tries(v string) int {
	b, _ := os.ReadFile(triedFile())
	was, n, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
	if was != v {
		return 0
	}
	k, _ := strconv.Atoi(n)
	return k
}

var agentUpdates = &looker{poke: make(chan struct{}, 1), first: 2 * time.Minute, every: lookEvery, check: 5 * time.Second,
	file: updateFile, skip: func(v string) bool { return tries(v) >= 3 }, found: func(release) {}, log: logf,
	ready: quietHere, none: func(error) {}, put: func(r release, file string) error { return startUpdate(file) }}

var quietSince time.Time

// quietHere is true once nobody has been controlling this PC or moving files for two
// minutes. Mini windows don't count: they come back by themselves.
func quietHere() bool {
	_, full := watchers()
	question.Lock()
	asking := question.answer != nil
	question.Unlock()
	if full || asking || len(filingNow()) > 0 || room.now().State != lit {
		quietSince = time.Time{}
		return false
	}
	if quietSince.IsZero() {
		quietSince = time.Now()
	}
	return time.Since(quietSince) > quietFor
}

var quietFor = 2 * time.Minute

// startUpdate runs the new version, outside the group of programs that end with the service.
func startUpdate(file string) error {
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &tok); err != nil {
		return err
	}
	defer tok.Close()
	h, err := launch(tok, file, "--update")
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	windows.WaitForSingleObject(h, 120000) // it ends this one long before that
	return errors.New("it didn't take over")
}

// updateService is the new version putting itself in place of the installed one.
func updateService() error {
	me, err := os.Executable()
	if err != nil {
		return err
	}
	if same(me, installedExe()) {
		return errors.New("already in place")
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(svcName)
	if err != nil {
		return err
	}
	defer s.Close()
	old, next := installedExe()+".old", installedExe()+".new"
	// Everything is ready beside it before the old one stops, and the swap itself is one
	// step, so there's a whole one there even if the power goes.
	if err := copyWhole(installedExe(), old); err != nil {
		return err
	}
	if err := copyWhole(me, next); err != nil {
		return err
	}
	n := tries(version) + 1
	os.WriteFile(triedFile(), []byte(version+" "+strconv.Itoa(n)), 0o600)
	swap := func(from string) error {
		stopService(s)
		var err error
		for i := 0; i < 60; i++ { // it can take a moment to let go
			if err = os.Rename(from, installedExe()); err == nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if e := s.Start("--service"); e != nil && err == nil {
			err = e
		}
		return err
	}
	logf("updating to %s", version)
	err = swap(next)
	if err == nil {
		err = selfCheck()
	}
	if err != nil {
		logf("%s doesn't work here, so back to the old one: %v", version, err)
		if e := swap(old); e != nil {
			logf("going back: %v", e)
		}
		os.Remove(next)
		return err
	}
	os.Remove(old)
	os.Remove(triedFile())
	logf("updated to %s", version)
	return nil
}

// copyWhole copies a file and makes sure all of it is on the disk.
func copyWhole(from, to string) error {
	if err := copyFile(from, to); err != nil {
		return err
	}
	f, err := os.OpenFile(to, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// tidyUpdate removes what the last update left behind.
func tidyUpdate(files ...string) {
	for i := 0; i < 40; i++ {
		left := false
		for _, f := range files {
			if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
				left = true
			}
		}
		if !left {
			return
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// ---- The app itself. It swaps the file it was started from and starts that again, when
// it's in the tray or the person presses Update.

func (t *tray) updateFile() string {
	f, _ := optionsFile()
	return filepath.Join(filepath.Dir(f), "NextRoom.exe")
}

func (t *tray) startUpdates() {
	me, _ := os.Executable()
	go tidyUpdate(me + ".old")
	t.updates = &looker{poke: make(chan struct{}, 1), first: lookFirst, every: lookEvery, check: 2 * time.Second,
		file: t.updateFile, skip: func(string) bool { return t.stays.Load() && !t.pressed.Load() }, log: func(string, ...any) {},
		none: func(err error) {
			if t.pressed.Swap(false) {
				t.w.later(func() {
					t.tellUpdate(updateIdle)
					messageBox(lookedFor(err), 0x40040)
				})
			}
		},
		found: func(r release) { t.w.later(func() { t.offer(r.Version) }) },
		ready: func() bool {
			if t.pressed.Load() {
				return true
			}
			if !t.away.Load() || t.stays.Load() {
				return false
			}
			for _, d := range t.all() {
				d.mu.Lock()
				busy := d.working
				d.mu.Unlock()
				if busy {
					return false
				}
			}
			return true
		},
		put: func(r release, file string) error {
			err := t.restartAs(file)
			if t.pressed.Swap(false) && err != nil {
				t.w.later(func() {
					t.tellUpdate(updateIdle)
					messageBox("The update didn't go in: "+strings.TrimSpace(err.Error()), 0x40030)
				})
			}
			return err
		}}
	go t.updates.run()
}

// all is the list of PCs, asked for on the window's own thread.
func (t *tray) all() []*device {
	c := make(chan []*device, 1)
	t.w.later(func() { c <- append([]*device{}, win.pcs...) })
	select {
	case l := <-c:
		return l
	case <-time.After(5 * time.Second):
		return nil
	}
}

// tellUpdate changes what the Update button says.
func (t *tray) tellUpdate(s string) {
	t.update = s
	if k := win.kids[idUpdate]; k != 0 {
		win.labels[idUpdate] = s
		pInvalidate.Call(k, 0, 0)
	}
}

func (t *tray) pressUpdate() {
	switch {
	case t.pressed.Swap(true): // already at it
	case t.updates == nil:
		t.pressed.Store(false)
		messageBox(lookedFor(nil), 0x40040)
	case t.newer != "":
		t.tellUpdate(updateGoes)
	default:
		t.tellUpdate(updateLooks)
		t.updates.hurry()
	}
}

func (t *tray) offer(v string) {
	t.newer = v
	if t.pressed.Load() {
		t.tellUpdate(updateGoes)
		return
	}
	if win.kids[idTray] != 0 { // the pages with the row at the bottom
		win.show(win.page)
	}
}

// restartAs puts the new version where this one is and starts it. The new one asks this
// one to go, the way it does when a newer copy is opened by hand.
func (t *tray) restartAs(file string) error {
	me, err := os.Executable()
	if err != nil {
		return err
	}
	how := "--updated"
	if t.away.Load() {
		how = "--tray"
	}
	run := me
	if err := swapRunning(me, file); err != nil {
		run = file // it's somewhere this app can't write, so the new one runs from its own place
	}
	if err = begin(run, how); err == nil {
		time.Sleep(25 * time.Second) // it ends this one long before that
		err = errors.New("the new version didn't start")
	}
	if run == me {
		os.Remove(me)
		os.Rename(me+".old", me)
	}
	return err
}

// swapRunning replaces a program that's running. Windows lets it be renamed, just not
// written to.
func swapRunning(me, file string) error {
	if same(me, file) {
		return nil
	}
	if err := copyWhole(file, me+".new"); err != nil {
		return err
	}
	os.Remove(me + ".old")
	if err := os.Rename(me, me+".old"); err != nil {
		os.Remove(me + ".new")
		return err
	}
	if err := os.Rename(me+".new", me); err != nil {
		os.Rename(me+".old", me)
		return err
	}
	return nil
}

func begin(exe, arg string) error {
	si := windows.StartupInfo{}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(utf16(exe), utf16(syscall.EscapeArg(exe)+" "+arg), nil, nil, false, 0, nil, nil, &si, &pi); err != nil {
		return fmt.Errorf("starting it: %w", err)
	}
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}
