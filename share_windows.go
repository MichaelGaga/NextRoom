package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	pGetClipboardData    = user32.NewProc("GetClipboardData")
	pClipFormatAvailable = user32.NewProc("IsClipboardFormatAvailable")
	pClipSequence        = user32.NewProc("GetClipboardSequenceNumber")
	pRegisterClipFormat  = user32.NewProc("RegisterClipboardFormatW")
	pAddClipListener     = user32.NewProc("AddClipboardFormatListener")
	pGlobalSize          = kernel32.NewProc("GlobalSize")
	pDragQueryFile       = shell32.NewProc("DragQueryFileW")
	pDragQueryPoint      = shell32.NewProc("DragQueryPoint")
	pDragFinish          = shell32.NewProc("DragFinish")
	pDragAcceptFiles     = shell32.NewProc("DragAcceptFiles")
	comdlg32             = windows.NewLazySystemDLL("comdlg32.dll")
	pGetOpenFileName     = comdlg32.NewProc("GetOpenFileNameW")
)

func clipFormat(name string) uintptr { f, _, _ := pRegisterClipFormat.Call(u(name)); return f }

func clipSeq() uint32 { n, _, _ := pClipSequence.Call(); return uint32(n) }

func hasClip(f uintptr) bool { r, _, _ := pClipFormatAvailable.Call(f); return r != 0 }

// onClipboard opens the clipboard, waiting a moment if another program has it.
func onClipboard(hwnd uintptr, f func() error) error {
	for i := 0; ; i++ {
		if ok, _, _ := pOpenClipboard.Call(hwnd); ok != 0 {
			break
		}
		if i == 20 {
			return errors.New("another program is using the clipboard")
		}
		time.Sleep(15 * time.Millisecond)
	}
	defer pCloseClipboard.Call()
	return f()
}

func getClip(f uintptr) []byte {
	h, _, _ := pGetClipboardData.Call(f)
	if h == 0 {
		return nil
	}
	n, _, _ := pGlobalSize.Call(h)
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 || n == 0 || n > fullClip {
		return nil
	}
	defer pGlobalUnlock.Call(h)
	return append([]byte{}, unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), n)...)
}

func putClip(f uintptr, d []byte) error {
	h, _, e := pGlobalAlloc.Call(2, uintptr(len(d)))
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		return e
	}
	copy(unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), len(d)), d)
	pGlobalUnlock.Call(h)
	if r, _, e := pSetClipboardData.Call(f, h); r == 0 {
		return e
	}
	return nil
}

// ours marks what came from the other PC, so it isn't sent straight back.
func ours() uintptr { return clipFormat("Next Room shared") }

// secret is true when a password manager has asked for its copy to be left alone.
func secret() bool {
	if hasClip(clipFormat("ExcludeClipboardContentFromMonitorProcessing")) || hasClip(clipFormat("Clipboard Viewer Ignore")) {
		return true
	}
	if f := clipFormat("CanIncludeInClipboardHistory"); hasClip(f) {
		d := getClip(f)
		return len(d) >= 4 && binary.LittleEndian.Uint32(d) == 0
	}
	return false
}

type copied struct {
	seq            uint32
	secret, shared bool
	files          []string
	clip           clip
}

func readClipboard(hwnd uintptr) (c copied, err error) {
	err = onClipboard(hwnd, func() error {
		c.seq, c.secret, c.shared = clipSeq(), secret(), hasClip(ours())
		if hasClip(15) { // HDROP
			h, _, _ := pGetClipboardData.Call(15)
			c.files = dropped(h)
			return nil
		}
		c.clip = clip{}
		if d := getClip(13); len(d) > 1 {
			for i := 0; i+1 < len(d); i += 2 {
				if d[i] == 0 && d[i+1] == 0 {
					d = d[:i]
					break
				}
			}
			c.clip[clipText] = d[:len(d)&^1]
			if h := getClip(clipFormat(clipHTML)); h != nil {
				c.clip[clipHTML] = h
			}
		} else if hasClip(8) {
			if d := getClip(8); goodDIB(d) {
				c.clip[clipDIB] = d
			}
		}
		return nil
	})
	return
}

func writeClipboard(hwnd uintptr, c clip) error {
	return onClipboard(hwnd, func() error {
		pEmptyClipboard.Call()
		putClip(ours(), []byte{1})
		var err error
		for k, d := range c {
			var e error
			switch k {
			case clipText:
				e = putClip(13, append(append([]byte{}, d...), 0, 0))
			case clipHTML:
				e = putClip(clipFormat(clipHTML), append(append([]byte{}, d...), 0))
			case clipDIB:
				e = putClip(8, d)
			}
			if e != nil {
				err = e
			}
		}
		return err
	})
}

func dropped(h uintptr) (out []string) {
	n, _, _ := pDragQueryFile.Call(h, 0xFFFFFFFF, 0, 0)
	for i := uintptr(0); i < n; i++ {
		l, _, _ := pDragQueryFile.Call(h, i, 0, 0)
		b := make([]uint16, l+1)
		pDragQueryFile.Call(h, i, uintptr(unsafe.Pointer(&b[0])), l+1)
		out = append(out, windows.UTF16ToString(b))
	}
	return
}

func writeFiles(hwnd uintptr, paths []string) error {
	b := make([]byte, 20) // DROPFILES
	b[0], b[16] = 20, 1   // where the names start, and that they're wide
	for _, p := range paths {
		w, err := windows.UTF16FromString(p)
		if err != nil {
			return err
		}
		for _, c := range w {
			b = binary.LittleEndian.AppendUint16(b, c)
		}
	}
	b = append(b, 0, 0)
	return onClipboard(hwnd, func() error {
		pEmptyClipboard.Call()
		putClip(ours(), []byte{1})
		putClip(clipFormat("Preferred DropEffect"), []byte{1, 0, 0, 0}) // copy, not move
		return putClip(15, b)
	})
}

func freeSpace(dir string) uint64 {
	var n uint64
	if windows.GetDiskFreeSpaceEx(utf16(dir), &n, nil, nil) != nil {
		return 1 << 62
	}
	return n
}

// ---- The two parts that run on the controlled PC as the person signed in there.

// owner makes a window nobody sees: the clipboard has to belong to one.
func owner() uintptr {
	h, _, _ := pCreateWindowEx.Call(0, u("STATIC"), 0, 0, 0, 0, 0, 0, ^uintptr(2), 0, 0, 0)
	return h
}

func filesHelper() {
	runtime.LockOSThread()
	desk, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, 0)
	if err != nil {
		reply(os.Stdout, true, "that PC's desktop can't be found")
		os.Exit(1)
	}
	hwnd := owner()
	err = serveFiles(os.Stdin, os.Stdout, place{desktop: desk, temp: os.TempDir(), free: freeSpace,
		copied: func(p []string) error { return writeFiles(hwnd, p) },
		clip: func(seq uint32) ([]string, error) {
			c, err := readClipboard(hwnd)
			if err == nil && (c.seq != seq || len(c.files) == 0) {
				err = errors.New("something else was copied there since")
			}
			return c.files, err
		}})
	if err != nil {
		os.Exit(1)
	}
}

// Messages between the agent and the clipboard helper: kind, length, data.
const (
	hReady = 'r'
	hClip  = 'c'
	hFiles = 'f'
	hDone  = 'k'
)

func putMsg(w io.Writer, kind byte, d []byte) error {
	_, err := w.Write(append(binary.BigEndian.AppendUint32([]byte{kind}, uint32(len(d))), d...))
	return err
}

func getMsg(r io.Reader) (byte, []byte, error) {
	var h [5]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(h[1:])
	if n > maxClip+1024 {
		return 0, nil, errors.New("too long")
	}
	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	return h[0], b, err
}

func clipHelper() {
	runtime.LockOSThread()
	w := makeWindow("Next Room clipboard", 0x80, 0x80000000, 10, 10)
	win = w
	w.page = "clip"
	var out sync.Mutex
	say := func(k byte, d []byte) { out.Lock(); putMsg(os.Stdout, k, d); out.Unlock() }
	var bell *time.Timer
	bell = time.AfterFunc(time.Hour, func() { w.later(func() { tellCopied(w.hwnd, say) }) })
	w.copiedThere = func() { bell.Reset(60 * time.Millisecond) } // programs often copy in a few steps
	pAddClipListener.Call(w.hwnd)
	go func() {
		say(hReady, nil)
		for {
			k, b, err := getMsg(os.Stdin)
			if err != nil {
				os.Exit(0)
			}
			if k != hClip {
				continue
			}
			c, err := unpackClip(b)
			w.later(func() {
				if err == nil {
					writeClipboard(w.hwnd, c)
				}
				say(hDone, nil)
			})
		}
	}()
	w.loop()
}

func tellCopied(hwnd uintptr, say func(byte, []byte)) {
	c, err := readClipboard(hwnd)
	if err != nil || c.shared || c.secret {
		return
	}
	if len(c.files) > 0 {
		go func() {
			_, total, _ := listItems(c.files)
			b, _ := json.Marshal(offer{c.seq, len(c.files), total, filepath.Base(c.files[0])})
			say(hFiles, b)
		}()
		return
	}
	if len(c.clip) == 0 {
		return
	}
	if b, err := c.clip.pack(); err == nil {
		say(hClip, b)
	}
}

// ---- The agent's side of those two.

var errLockedPC = errors.New("that PC is locked, so sign in there first")

// person is the one signed in at the screen. Sharing waits until that PC is unlocked:
// getting past the password here must not get anyone past the lock screen.
func person() (windows.Token, error) {
	l := locked(session)
	if l == 2 {
		h, _, _ := pOpenInputDesktop.Call(0, 0, 1)
		if h == 0 || deskName(h) != "Default" {
			l = 1
		}
		if h != 0 {
			pCloseDesktop.Call(h)
		}
	}
	if l == 1 {
		return 0, errLockedPC
	}
	var tok windows.Token
	if err := windows.WTSQueryUserToken(session, &tok); err != nil {
		if extra != "" { // only when trying it out where there's no sign-in
			var t windows.Token
			err = windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &t)
			return t, err
		}
		return 0, errors.New("nobody is signed in on that PC yet")
	}
	return tok, nil
}

type helper struct {
	mu   sync.Mutex
	in   *os.File
	out  *os.File
	proc windows.Handle
}

func (h *helper) kill() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.proc != 0 {
		windows.TerminateProcess(h.proc, 1)
	}
}

// finish waits for it to end, and says how it went.
func (h *helper) finish() (code uint32) {
	if e, _ := windows.WaitForSingleObject(h.proc, 15000); e != windows.WAIT_OBJECT_0 {
		h.kill()
		windows.WaitForSingleObject(h.proc, 3000)
	}
	windows.GetExitCodeProcess(h.proc, &code)
	h.in.Close()
	h.out.Close()
	h.mu.Lock()
	windows.CloseHandle(h.proc)
	h.proc = 0
	h.mu.Unlock()
	return
}

var launching sync.Mutex

func startHelper(arg string) (*helper, error) {
	tok, err := person()
	if err != nil {
		return nil, err
	}
	defer tok.Close()
	launching.Lock() // one at a time, so that none gets another's ends
	defer launching.Unlock()
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	defer inR.Close()
	defer outW.Close()
	const inherit = windows.HANDLE_FLAG_INHERIT
	// Only its own two ends. With a copy of ours it would never notice that we've left.
	for f, on := range map[*os.File]uint32{inR: inherit, inW: 0, outR: 0, outW: inherit} {
		if err := windows.SetHandleInformation(windows.Handle(f.Fd()), inherit, on); err != nil {
			inW.Close()
			outR.Close()
			return nil, err
		}
	}
	exe, err := os.Executable()
	if err == nil {
		var p windows.Handle
		if p, err = launchWith(tok, exe, arg, windows.Handle(inR.Fd()), windows.Handle(outW.Fd())); err == nil {
			return &helper{in: inW, out: outR, proc: p}, nil
		}
	}
	inW.Close()
	outR.Close()
	return nil, err
}

// share looks after the clipboard while someone is controlling this PC.
var share struct {
	sync.Mutex
	h     *helper
	ready bool
	tried time.Time
}

var (
	shareDone = make(chan struct{}, 1)
	sharePoke = make(chan struct{}, 1)
)

func shareLoop() {
	for {
		select {
		case <-sharePoke:
		case <-time.After(time.Second):
		}
		var full []*visit
		for _, v := range everyone() {
			if v.full.Load() {
				full = append(full, v)
			}
		}
		can := false
		if len(full) > 0 {
			if t, err := person(); err == nil {
				t.Close()
				can = true
			}
		}
		share.Lock()
		h := share.h
		share.Unlock()
		switch {
		case h != nil && !can:
			h.in.Close() // it leaves by itself
		case h == nil && can && time.Since(share.tried) > 3*time.Second:
			share.tried = time.Now()
			if h, err := startHelper("--clip"); err != nil {
				logf("clipboard: %v", err)
			} else {
				share.Lock()
				share.h = h
				share.Unlock()
				go listenHelper(h)
			}
		}
		share.Lock()
		ready := share.ready && can
		share.Unlock()
		for _, v := range full {
			if v.shares != ready {
				v.shares = ready
				v.send(mShare, []byte{b2i(ready)})
			}
		}
	}
}

func pokeShare() {
	select {
	case sharePoke <- struct{}{}:
	default:
	}
}

func listenHelper(h *helper) {
	for {
		k, b, err := getMsg(h.out)
		if err != nil {
			break
		}
		switch k {
		case hReady:
			share.Lock()
			share.ready = true
			share.Unlock()
			pokeShare()
		case hDone:
			select {
			case shareDone <- struct{}{}:
			default:
			}
		case hClip, hFiles:
			kind := byte(mClip)
			if k == hFiles {
				kind = mOffer
			}
			for _, v := range everyone() {
				if v.full.Load() {
					v.send(kind, b)
				}
			}
		}
	}
	share.Lock()
	share.h, share.ready = nil, false
	share.Unlock()
	h.kill()
	h.finish()
	pokeShare()
}

// putHere puts what the other PC sent on this clipboard, and waits until it's there, so
// that a paste right behind it pastes the right thing.
func putHere(b []byte) {
	share.Lock()
	h := share.h
	ok := share.ready
	share.Unlock()
	if h == nil || !ok {
		return
	}
	select {
	case <-shareDone:
	default:
	}
	if putMsg(h.in, hClip, b) != nil {
		return
	}
	select {
	case <-shareDone:
	case <-time.After(3 * time.Second):
	}
}

// filing is the connections that are moving files right now.
var filing struct {
	sync.Mutex
	list map[*link]bool
}

func moveFiles(l *link, from string) {
	defer l.c.Close()
	filing.Lock()
	if filing.list == nil {
		filing.list = map[*link]bool{}
	}
	many := len(filing.list) >= maxVisits
	if !many {
		filing.list[l] = true
	}
	filing.Unlock()
	if many {
		l.send(mFiles, []byte{1}, []byte("that PC is busy with other files"))
		return
	}
	defer func() { filing.Lock(); delete(filing.list, l); filing.Unlock() }()
	h, err := startHelper("--files")
	if err != nil {
		logf("%s files: %v", from, err)
		l.send(mFiles, []byte{1}, []byte(err.Error()))
		return
	}
	if l.send(mFiles, []byte{0}) == nil {
		relay(l, h.in, h.out, h.kill)
	}
	logf("%s files: finished, %d", from, h.finish())
}

func filingNow() (out []*link) {
	filing.Lock()
	defer filing.Unlock()
	for l := range filing.list {
		out = append(out, l)
	}
	return
}

// ---- The controlling PC's side.

type openFileName struct {
	Size                 uint32
	Owner, Inst          uintptr
	Filter               *uint16
	Custom               *uint16
	MaxCustom, FilterIdx uint32
	File                 *uint16
	MaxFile              uint32
	Title                *uint16
	MaxTitle             uint32
	Dir, Caption         *uint16
	Flags                uint32
	Off, ExtOff          uint16
	DefExt               *uint16
	Data, Hook           uintptr
	Template             *uint16
	Res                  uintptr
	Res2, FlagsEx        uint32
}

func pickFiles(hwnd uintptr, caption string) (out []string) {
	b := make([]uint16, 64<<10)
	o := openFileName{Owner: hwnd, File: &b[0], MaxFile: uint32(len(b)), Caption: utf16(caption), Flags: 0x80000 | 0x200 | 0x1000 | 0x800 | 0x8} // explorer, several, must exist, leave the current folder alone
	o.Size = uint32(unsafe.Sizeof(o))
	if ok, _, _ := pGetOpenFileName.Call(uintptr(unsafe.Pointer(&o))); ok == 0 {
		return nil
	}
	var parts []string
	for i := 0; i < len(b) && b[i] != 0; {
		s := windows.UTF16ToString(b[i:])
		parts = append(parts, s)
		for b[i] != 0 {
			i++
		}
		i++
	}
	if len(parts) < 2 {
		return parts
	}
	for _, p := range parts[1:] {
		out = append(out, filepath.Join(parts[0], p))
	}
	return
}

func openFolder(dir string) {
	windows.ShellExecute(0, utf16("explore"), utf16(dir), nil, nil, 1)
}

func launchWith(tok windows.Token, exe, args string, in, out windows.Handle) (windows.Handle, error) {
	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, tok, false); err != nil {
		return 0, err
	}
	defer windows.DestroyEnvironmentBlock(env)
	si := windows.StartupInfo{Desktop: utf16(`winsta0\default`)}
	si.Cb = uint32(unsafe.Sizeof(si))
	if in != 0 {
		si.Flags, si.StdInput, si.StdOutput, si.StdErr = windows.STARTF_USESTDHANDLES, in, out, out
	}
	var pi windows.ProcessInformation
	cmd := syscall.EscapeArg(exe) + " " + args
	err := windows.CreateProcessAsUser(tok, utf16(exe), utf16(cmd), nil, nil, in != 0,
		windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW, env, nil, &si, &pi)
	if err != nil {
		return 0, fmt.Errorf("starting as the person signed in: %w", err)
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}
