// Staying in the tray, starting with Windows, and keeping to one copy at a time.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	pShellNotifyIcon   = shell32.NewProc("Shell_NotifyIconW")
	pFindWindow        = user32.NewProc("FindWindowW")
	pRegisterMessage   = user32.NewProc("RegisterWindowMessageW")
	pSetForeground     = user32.NewProc("SetForegroundWindow")
	pAllowForeground   = user32.NewProc("AllowSetForegroundWindow")
	pCreatePopupMenu   = user32.NewProc("CreatePopupMenu")
	pDestroyMenu       = user32.NewProc("DestroyMenu")
	pAppendMenu        = user32.NewProc("AppendMenuW")
	pTrackPopupMenu    = user32.NewProc("TrackPopupMenu")
	pEndMenu           = user32.NewProc("EndMenu")
	pSetMenuDefault    = user32.NewProc("SetMenuDefaultItem")
	pSendMessageTimed  = user32.NewProc("SendMessageTimeoutW")
	pIsIconic          = user32.NewProc("IsIconic")
	pGetWindowThreadID = user32.NewProc("GetWindowThreadProcessId")
)

const (
	trayTitle = "Next Room in the tray" // of the window nobody sees that owns the icon

	mTray    = 0x8020 // the icon was pressed
	mOpen    = 0x8021 // another copy was started: show this one
	mQuit    = 0x8022 // a newer copy was started: make way
	mVersion = 0x8023 // which version is this?
)

// options is what the person ticked, for the app on this PC.
type options struct {
	Quits bool // closing the window ends the app instead of leaving it in the tray
	Told  bool // they've been told where it goes
	Kept  int  // the version of the copy that starts with Windows
	Stays bool // no updates
	Ran   int  // the last version that ran
}

func optionsFile() (string, error) {
	f, err := savedFile()
	return filepath.Join(filepath.Dir(f), "options.json"), err
}

func loadOptions() (o options) {
	if f, err := optionsFile(); err == nil {
		if b, err := os.ReadFile(f); err == nil {
			json.Unmarshal(b, &o)
		}
	}
	return
}

func (o options) save() error {
	f, err := optionsFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(o)
	if err := os.WriteFile(f+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(f+".new", f)
}

type notifyIcon struct {
	Size                uint32
	Hwnd                uintptr
	ID, Flags, Callback uint32
	Icon                uintptr
	Tip                 [128]uint16
	State, StateMask    uint32
	Info                [256]uint16
	Version             uint32
	InfoTitle           [64]uint16
	InfoFlags           uint32
	Guid                [16]byte
	BalloonIcon         uintptr
}

func put16(to []uint16, s string) {
	w, _ := windows.UTF16FromString(s)
	copy(to[:len(to)-1], w)
}

// tray is the icon by the clock.
type tray struct {
	w       *window // the one nobody sees
	icon    uintptr
	on      bool
	again   uint32 // Windows' message for "the taskbar is new, put your icon back"
	opts    options
	parked  bool // the window is hidden and nothing is connected
	leaving bool
	inMenu  bool

	updates *looker
	newer   string      // the version that's ready to go in
	away    atomic.Bool // the same as parked, for the one doing the updates
	stays   atomic.Bool
	pressed atomic.Bool // they pressed Update
}

func (t *tray) notify(action uintptr, title, balloon string) bool {
	n := notifyIcon{Hwnd: t.w.hwnd, ID: 1, Flags: 7, Callback: mTray, Icon: t.icon} // message, icon, tip
	n.Size = uint32(unsafe.Sizeof(n))
	put16(n.Tip[:], "Next Room")
	if balloon != "" {
		n.Flags |= 0x10
		n.InfoFlags = 1
		put16(n.InfoTitle[:], title)
		put16(n.Info[:], balloon)
	}
	ok, _, _ := pShellNotifyIcon.Call(action, uintptr(unsafe.Pointer(&n)))
	return ok != 0
}

func (t *tray) add() {
	t.on = t.notify(0, "", "")
}

// startTray makes the icon. At sign-in the taskbar may not be there yet, so it keeps trying.
func startTray() *tray {
	t := &tray{w: makeWindow(trayTitle, 0x80, 0x80000000, 10, 10), opts: loadOptions()}
	t.w.page = "tray"
	t.w.tray = t
	r, _, _ := pRegisterMessage.Call(u("TaskbarCreated"))
	t.again = uint32(r)
	var inst windows.Handle
	windows.GetModuleHandleEx(0, nil, &inst)
	t.icon, _, _ = pLoadIcon.Call(uintptr(inst), 1)
	t.add()
	go func() {
		for i := 0; i < 60; i++ {
			time.Sleep(2 * time.Second)
			done := make(chan bool, 1)
			t.w.later(func() {
				if !t.on {
					t.add()
				}
				done <- t.on
			})
			if <-done {
				return
			}
		}
	}()
	return t
}

// other finds a copy that's already running. If this one is newer it asks that one to go.
func other() (stay bool) {
	h, _, _ := pFindWindow.Call(u("NextRoom"), u(trayTitle))
	if h == 0 {
		return true
	}
	var theirs uintptr
	if ok, _, _ := pSendMessageTimed.Call(h, mVersion, 0, 0, 2, 3000, uintptr(unsafe.Pointer(&theirs))); ok != 0 && int(theirs) >= number(version) {
		var pid uint32
		pGetWindowThreadID.Call(h, uintptr(unsafe.Pointer(&pid)))
		pAllowForeground.Call(uintptr(pid))
		pPostMessage.Call(h, mOpen, 0, 0)
		return false
	}
	pPostMessage.Call(h, mQuit, 0, 0)
	for i := 0; i < 50; i++ {
		time.Sleep(100 * time.Millisecond)
		if h, _, _ := pFindWindow.Call(u("NextRoom"), u(trayTitle)); h == 0 {
			break
		}
	}
	return true
}

// park disconnects every PC while nobody's looking, so none of them says it's being
// watched all day. Files on their way have a connection of their own and carry on.
func (d *device) park(on bool) {
	d.mu.Lock()
	same := d.parked == on
	d.parked = on
	d.mu.Unlock()
	if same {
		return
	}
	if on {
		d.hangUp()
	} else {
		d.poke()
	}
}

func (t *tray) hide() {
	win.release()
	pShowWindow.Call(win.hwnd, 0)
	t.park(true)
	if !t.opts.Told {
		t.opts.Told = true
		t.opts.save()
		t.notify(1, "Next Room is still running", "It's here by the clock. Click it to open it again, or right-click it to quit.")
	}
}

func (t *tray) park(on bool) {
	t.parked = on
	t.away.Store(on)
	for _, d := range win.pcs {
		d.park(on)
	}
}

func (t *tray) open() {
	t.park(false)
	how := uintptr(5)
	if r, _, _ := pIsIconic.Call(win.hwnd); r != 0 {
		how = 9 // out of the taskbar
	}
	pShowWindow.Call(win.hwnd, how)
	pSetForeground.Call(win.hwnd)
	win.tellOptions()
	pInvalidate.Call(win.hwnd, 0, 1)
}

// quit ends the app. It asks first if files are still on their way.
func (t *tray) quit(ask bool) {
	if ask {
		for _, d := range win.pcs {
			d.mu.Lock()
			busy := d.working
			d.mu.Unlock()
			if busy {
				if messageBox("Files are still on their way to or from "+d.label()+".\n\nQuit and stop them?", 0x40134) != 6 { // Yes, with No picked
					return
				}
				break
			}
		}
	}
	t.leaving = true
	win.release()
	time.Sleep(30 * time.Millisecond)
	t.notify(2, "", "")
	pDestroyWindow.Call(win.hwnd)
}

func (t *tray) menu() {
	m, _, _ := pCreatePopupMenu.Call()
	defer pDestroyMenu.Call(m)
	tick := uintptr(0)
	if startsWithWindows() {
		tick = 8
	}
	pAppendMenu.Call(m, 0, 1, u("Open Next Room"))
	pAppendMenu.Call(m, tick, 2, u("Start with Windows"))
	pAppendMenu.Call(m, 0x800, 0, 0)
	pAppendMenu.Call(m, 0, 3, u("Quit"))
	pSetMenuDefault.Call(m, 1, 0)
	var p point
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	pSetForeground.Call(t.w.hwnd) // or the menu won't close when they click elsewhere
	t.inMenu = true
	r, _, _ := pTrackPopupMenu.Call(m, 0x100|0x2|0x20, uintptr(p.X), uintptr(p.Y), 0, t.w.hwnd, 0)
	t.inMenu = false
	pPostMessage.Call(t.w.hwnd, 0, 0, 0)
	switch r {
	case 1:
		t.open()
	case 2:
		win.setStart(tick == 0)
	case 3:
		t.quit(true)
	}
}

func (t *tray) handle(msg uint32, wp, lp uintptr) (uintptr, bool) {
	switch msg {
	case mTray:
		switch uint32(lp & 0xFFFF) {
		case 0x202, 0x405: // clicked, or its message was
			t.open()
		case 0x205:
			t.menu()
		}
		return 0, true
	case mOpen:
		t.open()
		return 0, true
	case mQuit:
		if t.inMenu { // close that first, or it would hold everything up
			pEndMenu.Call()
			t.w.later(func() { t.quit(false) })
		} else {
			t.quit(false)
		}
		return 0, true
	case mVersion:
		return uintptr(number(version)), true
	case t.again:
		if t.again != 0 {
			t.add()
			return 0, true
		}
	}
	return 0, false
}

// ---- Starting with Windows. It starts a copy kept in one place, so it still works after
// the downloaded one is moved or deleted.

const (
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	approvedKey = `Software\Microsoft\Windows\CurrentVersion\Explorer\StartupApproved\Run`
	runName     = "Next Room"
)

func keptExe() (string, error) {
	d, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	return filepath.Join(d, "Programs", "Next Room", "NextRoom.exe"), err
}

func startsWithWindows() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	if s, _, err := k.GetStringValue(runName); err != nil || s == "" {
		return false
	}
	a, err := registry.OpenKey(registry.CURRENT_USER, approvedKey, registry.QUERY_VALUE)
	if err != nil {
		return true
	}
	defer a.Close()
	b, _, err := a.GetBinaryValue(runName) // odd when it's switched off in Task Manager
	return err != nil || len(b) == 0 || b[0]&1 == 0
}

func startWithWindows(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if a, err := registry.OpenKey(registry.CURRENT_USER, approvedKey, registry.SET_VALUE); err == nil {
		a.DeleteValue(runName)
		a.Close()
	}
	if !on {
		if err := k.DeleteValue(runName); err != nil && err != registry.ErrNotExist {
			return err
		}
		return nil
	}
	to, err := keepCopy()
	if err != nil {
		return err
	}
	return k.SetStringValue(runName, `"`+to+`" --tray`)
}

func keepCopy() (string, error) {
	to, err := keptExe()
	if err != nil {
		return "", err
	}
	me, err := os.Executable()
	if err != nil {
		return "", err
	}
	if same(me, to) {
		return to, nil
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return "", err
	}
	if err := copyFile(me, to+".new"); err != nil {
		os.Remove(to + ".new")
		return "", err
	}
	for i := 0; ; i++ {
		if err = os.Rename(to+".new", to); err == nil {
			return to, nil
		}
		if i == 20 { // still in use
			os.Remove(to + ".new")
			return "", err
		}
		time.Sleep(150 * time.Millisecond)
	}
}

// keepUp gives the copy that starts with Windows this newer version.
func (t *tray) keepUp() {
	if t.opts.Kept < number(version) && startsWithWindows() && startWithWindows(true) == nil {
		t.opts.Kept = number(version)
		t.opts.save()
	}
}

func (w *window) setStart(on bool) {
	if err := startWithWindows(on); err != nil {
		messageBox("Windows didn't allow that: "+strings.TrimSpace(err.Error()), 0x40030)
	} else if on {
		w.tray.opts.Kept = number(version)
		w.tray.opts.save()
	}
	w.tellOptions()
}

// tellOptions makes the tick boxes show how things really are.
func (w *window) tellOptions() {
	if w.tray == nil {
		return
	}
	set := func(id int, on bool) {
		if h := w.kids[id]; h != 0 {
			pSendMessage.Call(h, 0xF1, uintptr(b2i(on)), 0)
		}
	}
	set(idStart, startsWithWindows())
	set(idTray, !w.tray.opts.Quits)
	set(idFresh, !w.tray.opts.Stays)
}

// optionKids and putOptions are the row at the bottom of the first two pages.
func (w *window) optionKids() {
	if w.tray == nil {
		return
	}
	w.kid(idStart, "BUTTON", "Start with Windows", 0x3, 16, 600)
	w.kid(idTray, "BUTTON", "Keep running in the tray when I close this", 0x3, 16, 600)
	w.kid(idFresh, "BUTTON", "Keep it up to date", 0x3, 16, 600)
	if w.tray.newer != "" {
		w.button(idUpdate, "Update")
	}
	w.button(idQuit, "Quit")
	w.tellOptions()
}

const optionsHeight = 60

func (w *window) putOptions(y int) {
	W, _ := w.size()
	s := w.s
	w.put(idStart, s(20), y+s(12), s(186), s(36))
	w.put(idTray, s(224), y+s(12), s(366), s(36))
	w.put(idFresh, s(598), y+s(12), s(172), s(36))
	w.put(idUpdate, W-s(222), y+s(9), s(96), s(42))
	w.put(idQuit, W-s(116), y+s(9), s(96), s(42))
}
