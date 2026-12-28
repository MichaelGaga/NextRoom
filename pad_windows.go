package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// xinput reads the controllers plugged into this PC.
type xinput struct{ get, set uintptr }

func openXinput() *xinput {
	for _, n := range []string{"xinput1_4.dll", "xinput1_3.dll"} {
		h, err := windows.LoadLibraryEx(n, 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
		if err != nil {
			continue
		}
		set, err := windows.GetProcAddress(h, "XInputSetState")
		if err != nil {
			continue
		}
		get, err := windows.GetProcAddressByOrdinal(h, 100) // the same as XInputGetState, with the Xbox button too
		if err != nil {
			if get, err = windows.GetProcAddress(h, "XInputGetState"); err != nil {
				continue
			}
		}
		return &xinput{get, set}
	}
	return nil
}

func (x *xinput) read(slot int) (r padReport, ok bool) {
	var s struct {
		Packet uint32
		Pad    padReport
		_      [8]byte // the fuller version may write a little more
	}
	e, _, _ := syscall.SyscallN(x.get, uintptr(slot), uintptr(unsafe.Pointer(&s)))
	return s.Pad, e == 0
}

func (x *xinput) rumble(slot int, large, small byte) {
	v := [2]uint16{uint16(large) * 257, uint16(small) * 257}
	syscall.SyscallN(x.set, uintptr(slot), uintptr(unsafe.Pointer(&v)))
}

// vigem talks to the driver that makes the controllers games see. Whatever it made goes
// away by itself when this closes, however that happens.
type vigem struct {
	h    windows.Handle
	stop chan struct{}
}

func busCode(n uint32, access uint32) uint32 { return 0x2A<<16 | access<<14 | (0x801+n)<<2 }

var (
	vigemPlug     = busCode(0x000, 2)
	vigemUnplug   = busCode(0x001, 2)
	vigemVersion  = busCode(0x002, 2)
	vigemWait     = busCode(0x003, 2)
	vigemNotify   = busCode(0x200, 3)
	vigemReport   = busCode(0x201, 2)
	vigemGUID     = windows.GUID{Data1: 0x96E42B22, Data2: 0xF5E9, Data3: 0x42F8, Data4: [8]byte{0xB0, 0x43, 0xED, 0x0F, 0x93, 0x2F, 0x01, 0x4F}}
	errPadTimeout = errors.New("the controller driver didn't answer")
)

// ioCall stays where it is in memory while the driver works on it.
type ioCall struct {
	ov      windows.Overlapped
	in, out [32]byte
	n       uint32
}

var ioCalls = sync.Pool{New: func() any { return new(ioCall) }}

// words builds a request: its own size, the controller's number, then the rest.
func words(serial uint32, rest ...byte) []byte {
	b := binary.LittleEndian.AppendUint32(nil, uint32(8+len(rest)))
	return append(binary.LittleEndian.AppendUint32(b, serial), rest...)
}

func (v *vigem) ask(code uint32, in []byte, out int, most uint32) ([]byte, error) {
	c := ioCalls.Get().(*ioCall)
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(ev)
	c.ov, c.n = windows.Overlapped{HEvent: ev}, 0
	copy(c.in[:], in)
	var to *byte
	if out > 0 {
		to = &c.out[0]
	}
	err = windows.DeviceIoControl(v.h, code, &c.in[0], uint32(len(in)), to, uint32(out), &c.n, &c.ov)
	if err == windows.ERROR_IO_PENDING {
		if s, _ := windows.WaitForSingleObject(ev, most); s != windows.WAIT_OBJECT_0 {
			windows.CancelIoEx(v.h, &c.ov)
			windows.GetOverlappedResult(v.h, &c.ov, &c.n, true)
			err = errPadTimeout
		} else {
			err = windows.GetOverlappedResult(v.h, &c.ov, &c.n, true)
		}
	}
	got := append([]byte(nil), c.out[:out]...)
	runtime.KeepAlive(c)
	ioCalls.Put(c)
	return got, err
}

func padPaths() []string {
	l, err := windows.CM_Get_Device_Interface_List("", &vigemGUID, windows.CM_GET_DEVICE_INTERFACE_LIST_PRESENT)
	if err != nil {
		return nil
	}
	var out []string
	for _, p := range l {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func openVigem() (padBus, error) {
	err := errors.New("the controller driver isn't there")
	for _, p := range padPaths() {
		var h windows.Handle
		h, err = windows.CreateFile(utf16(p), windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
			nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL|0x20000000|0x80000000|windows.FILE_FLAG_OVERLAPPED, 0) // no buffering, write through
		if err != nil {
			continue
		}
		v := &vigem{h: h, stop: make(chan struct{})}
		if _, err = v.ask(vigemVersion, words(1), 0, 3000); err == nil { // the number here is the version
			return v, nil
		}
		windows.CloseHandle(h)
	}
	return nil, err
}

func (v *vigem) close() {
	close(v.stop)
	windows.CancelIoEx(v.h, nil)
	windows.CloseHandle(v.h)
}

type vigemPad struct {
	v      *vigem
	serial uint32
	gone   chan struct{}
	mu     sync.Mutex
	last   padReport
	owed   bool // the driver hasn't taken the last one yet
	slow   bool // Windows is still setting it up, which can take a while the first time
	again  chan struct{}
}

func (v *vigem) plug(rumble func(large, small byte)) (madePad, error) {
	err := errors.New("no room for another controller")
	for n := uint32(1); n <= 16; n++ { // numbers in use by anything else are refused
		// type 0 is an Xbox 360 controller, then who made it (Microsoft) and which it is
		if _, err = v.ask(vigemPlug, words(n, 0, 0, 0, 0, 0x5E, 0x04, 0x8E, 0x02), 0, 5000); err != nil {
			continue
		}
		p := &vigemPad{v: v, serial: n, gone: make(chan struct{}), again: make(chan struct{}, 1)}
		// Asked only once for each: the driver doesn't survive being asked again. It gives
		// Windows a second, which isn't enough the first time a controller is ever plugged in.
		// Older drivers don't know the question.
		_, err = v.ask(vigemWait, words(n), 0, 8000)
		if err == windows.ERROR_DEVICE_HARDWARE_ERROR {
			p.slow = true
		} else if err != nil && err != windows.ERROR_INVALID_PARAMETER {
			v.ask(vigemUnplug, words(n), 0, 3000)
			return nil, err
		}
		go p.feed()
		go p.listen(rumble)
		return p, nil
	}
	return nil, err
}

// send hands over what is pressed now. The driver takes it only when Windows is about to ask
// the controller, some hundred times a second, and forgets it otherwise, so feed tries again.
func (p *vigemPad) send(r padReport) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.last = r
	return p.try()
}

func (p *vigemPad) try() error {
	_, err := p.v.ask(vigemReport, words(p.serial, p.last[:]...), 0, 2000)
	p.owed = err != nil
	if p.owed {
		select {
		case p.again <- struct{}{}:
		default:
		}
	}
	switch err {
	case windows.ERROR_ACCESS_DENIED, windows.ERROR_DEV_NOT_EXIST, windows.ERROR_INVALID_HANDLE, errPadTimeout:
		if !p.slow {
			return err
		}
	}
	return nil
}

func (p *vigemPad) feed() {
	start := time.Now()
	for {
		select {
		case <-p.gone:
			return
		case <-p.v.stop:
			return
		case <-p.again:
		}
		wait := time.Millisecond
		for n := 0; ; n++ {
			if n > 100 {
				wait = 50 * time.Millisecond // nobody is asking
			}
			select {
			case <-p.gone:
				return
			case <-p.v.stop:
				return
			case <-time.After(wait):
			}
			p.mu.Lock()
			if p.owed {
				p.try()
			}
			owed := p.owed
			p.slow = p.slow && owed && time.Since(start) < time.Minute
			p.mu.Unlock()
			if !owed {
				break
			}
		}
	}
}

func (p *vigemPad) settling() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.slow
}

func (p *vigemPad) unplug() {
	close(p.gone)
	p.v.ask(vigemUnplug, words(p.serial), 0, 3000)
}

// listen passes on what a game wants the motors to do.
func (p *vigemPad) listen(rumble func(large, small byte)) {
	for {
		b, err := p.v.ask(vigemNotify, words(p.serial, 0, 0, 0, 0), 12, windows.INFINITE)
		select {
		case <-p.gone:
			return
		case <-p.v.stop:
			return
		default:
		}
		if err != nil {
			if !p.settling() {
				return
			}
			time.Sleep(250 * time.Millisecond)
			continue
		}
		rumble(b[8], b[9])
	}
}

// The driver's installer, exactly the one its maker published. Anything else is refused.
const (
	padDriverURL = "https://github.com/nefarius/ViGEmBus/releases/download/v1.22.0/ViGEmBus_1.22.0_x64_x86_arm64.exe"
	padDriverSum = "89220a7865076b342892f98865f3499fb7c4cfd673159e89d352c360fd014c6a"
)

var padSetup struct {
	sync.Mutex
	busy bool
	why  string
}

func padsHere() padState {
	padSetup.Lock()
	defer padSetup.Unlock()
	switch {
	case padSetup.busy:
		return padState{State: padInstalling}
	case len(padPaths()) > 0:
		return padState{State: padReady}
	}
	return padState{State: padMissing, Why: padSetup.why}
}

func tellPads(vs []*visit) {
	b := padsHere().bytes()
	for _, v := range vs {
		v.send(mPad, b)
	}
}

// setUpPads installs the driver on this PC. It runs only when someone controlling it asked.
func setUpPads(v *visit) {
	padSetup.Lock()
	if padSetup.busy || len(padPaths()) > 0 {
		padSetup.Unlock()
		tellPads([]*visit{v})
		return
	}
	padSetup.busy, padSetup.why = true, ""
	padSetup.Unlock()
	logf("%s asked for the controller driver", v.from)
	tellPads(everyone())
	why := ""
	if err := installPads(); err != nil {
		logf("controller driver: %v", err)
		why = sentence(err.Error())
	}
	padSetup.Lock()
	padSetup.busy, padSetup.why = false, why
	padSetup.Unlock()
	tellPads(everyone())
}

func installPads() error {
	if extra != "" {
		time.Sleep(time.Second)
		return errors.New("this copy is only for trying things out")
	}
	f := filepath.Join(secretDir(), "ViGEmBus.exe") // only Windows and administrators can write here
	defer os.Remove(f)
	if err := fetch("the controller driver", padDriverURL, padDriverSum, f); err != nil {
		return err
	}
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Minute)
	defer stop()
	c := exec.CommandContext(ctx, f, "/exenoui", "/qn", "/norestart")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	c.WaitDelay = time.Second
	err := c.Run()
	code := c.ProcessState.ExitCode()
	restart := code == 3010 || code == 1641
	if err != nil && !restart {
		return fmt.Errorf("the controller driver didn't install (%d)", code)
	}
	for i := 0; i < 40; i++ {
		if len(padPaths()) > 0 {
			logf("controller driver installed")
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return errors.New("the driver is in. Restart that PC once to finish")
}
