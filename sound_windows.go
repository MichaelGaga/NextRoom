package main

import (
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows' own sound system (WASAPI). The controlled PC listens to whatever its speakers or
// headphones are given; this PC plays it on its own.

var (
	ole32         = windows.NewLazySystemDLL("ole32.dll")
	pCoCreate     = ole32.NewProc("CoCreateInstance")
	pMMThread     = windows.NewLazySystemDLL("avrt.dll").NewProc("AvSetMmThreadCharacteristicsW")
	clsEnumerator = windows.GUID{Data1: 0xBCDE0395, Data2: 0xE52F, Data3: 0x467C, Data4: [8]byte{0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}}
	iidEnumerator = windows.GUID{Data1: 0xA95664D2, Data2: 0x9614, Data3: 0x4F35, Data4: [8]byte{0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}}
	iidClient     = windows.GUID{Data1: 0x1CB9AD4C, Data2: 0xDBFA, Data3: 0x4C32, Data4: [8]byte{0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}}
	iidRender     = windows.GUID{Data1: 0xF294ACFC, Data2: 0x3146, Data3: 0x4483, Data4: [8]byte{0xA7, 0xBF, 0xAD, 0xDC, 0xA7, 0xC2, 0x60, 0xE2}}
	iidCapture    = windows.GUID{Data1: 0xC8ADBD64, Data2: 0xE71E, Data3: 0x48A0, Data4: [8]byte{0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}}
)

const (
	audLoopback = 0x00020000
	audEvent    = 0x00040000
	audConvert  = 0x80000000 | 0x08000000 // Windows turns whatever the speakers use into ours, and back
	audSilent   = 2
)

// What it listens to: 0 for the speakers themselves. The stand-in for Windows that this is
// tried in can't do that, so there it's 1, a microphone that hears the same.
var listenFlow, listenFlags uintptr = 0, audLoopback

// waveFormat is WAVEFORMATEX.
type waveFormat struct {
	Tag, Channels uint16
	Rate, Bytes   uint32
	Block, Bits   uint16
	Extra         uint16
}

// speakers is the sound output Windows uses by itself, open and running.
type speakers struct {
	all, dev, client, service com
	id                        string
	flow                      uintptr
	bell                      windows.Handle
	size                      uint32
	looked                    time.Time
}

func (s *speakers) current() (dev com, id string, err error) {
	if hr := s.all.call(4, s.flow, 0, uintptr(unsafe.Pointer(&dev.p))); bad(hr) {
		return com{}, "", failed{"looking for speakers", hr}
	}
	var name *uint16
	if hr := dev.call(5, uintptr(unsafe.Pointer(&name))); !bad(hr) && name != nil {
		id = windows.UTF16PtrToString(name)
		windows.CoTaskMemFree(unsafe.Pointer(name))
	}
	return dev, id, nil
}

// moved says if Windows has picked another output since, like headphones just plugged in.
func (s *speakers) moved() bool {
	if time.Since(s.looked) < time.Second {
		return false
	}
	s.looked = time.Now()
	dev, id, err := s.current()
	dev.free()
	return err != nil || id != s.id
}

// openSpeakers must be called, used and closed on one thread.
func openSpeakers(flow, flags uintptr, ms int, service *windows.GUID) (s *speakers, err error) {
	s = &speakers{looked: time.Now(), flow: flow}
	defer func() {
		if err != nil {
			s.close()
		}
	}()
	if r, _, _ := pCoCreate.Call(uintptr(unsafe.Pointer(&clsEnumerator)), 0, 0x17, uintptr(unsafe.Pointer(&iidEnumerator)), uintptr(unsafe.Pointer(&s.all.p))); bad(uint32(r)) {
		return s, failed{"starting", uint32(r)}
	}
	if s.dev, s.id, err = s.current(); err != nil {
		return s, err
	}
	if hr := s.dev.call(3, uintptr(unsafe.Pointer(&iidClient)), 0x17, 0, uintptr(unsafe.Pointer(&s.client.p))); bad(hr) {
		return s, failed{"opening the speakers", hr}
	}
	f := waveFormat{1, 2, soundRate, soundRate * 4, 4, 16, 0}
	if hr := s.client.call(3, 0, flags|audEvent|audConvert, uintptr(ms*10000), 0, uintptr(unsafe.Pointer(&f)), 0); bad(hr) {
		return s, failed{"using the speakers", hr}
	}
	if s.bell, err = windows.CreateEvent(nil, 0, 0, nil); err != nil {
		return s, err
	}
	for _, step := range []func() uint32{
		func() uint32 { return s.client.call(4, uintptr(unsafe.Pointer(&s.size))) },
		func() uint32 { return s.client.call(13, uintptr(s.bell)) },
		func() uint32 {
			return s.client.call(14, uintptr(unsafe.Pointer(service)), uintptr(unsafe.Pointer(&s.service.p)))
		},
	} {
		if hr := step(); bad(hr) {
			return s, failed{"getting the speakers ready", hr}
		}
	}
	return s, nil
}

func (s *speakers) close() {
	if s.client.p != nil {
		s.client.call(11)
	}
	for _, c := range []*com{&s.service, &s.client, &s.dev, &s.all} {
		c.free()
	}
	if s.bell != 0 {
		windows.CloseHandle(s.bell)
	}
}

func soundThread(do func() error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, 0); err == nil || err == windows.Errno(1) {
		defer windows.CoUninitialize()
	}
	return do()
}

func hurryThread() {
	var n uint32
	if pMMThread.Find() == nil {
		pMMThread.Call(uintptr(unsafe.Pointer(utf16("Audio"))), uintptr(unsafe.Pointer(&n)))
	}
}

func over(stop <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	default:
		return false
	}
}

func playHere(fill func([]int16), stop <-chan struct{}) error {
	out := make(chan error, 1)
	go func() { // a thread of its own: it's given a head start over everything else and then ends
		runtime.LockOSThread()
		out <- soundThread(func() error {
			hurryThread()
			return playOn(fill, stop)
		})
	}()
	return <-out
}

func playOn(fill func([]int16), stop <-chan struct{}) error {
	s, err := openSpeakers(0, 0, 30, &iidRender)
	if err != nil {
		return err
	}
	defer s.close()
	give := func() error {
		var used uint32
		if hr := s.client.call(6, uintptr(unsafe.Pointer(&used))); bad(hr) {
			return failed{"playing", hr}
		}
		n := s.size - min(used, s.size)
		if n == 0 {
			return nil
		}
		var to unsafe.Pointer
		if hr := s.service.call(3, uintptr(n), uintptr(unsafe.Pointer(&to))); bad(hr) {
			return failed{"playing", hr}
		}
		fill(unsafe.Slice((*int16)(to), 2*n))
		if hr := s.service.call(4, uintptr(n), 0); bad(hr) {
			return failed{"playing", hr}
		}
		return nil
	}
	if err := give(); err != nil {
		return err
	}
	if hr := s.client.call(10); bad(hr) {
		return failed{"starting the speakers", hr}
	}
	for !over(stop) {
		if r, _ := windows.WaitForSingleObject(s.bell, 200); r != windows.WAIT_OBJECT_0 && s.moved() {
			return nil
		}
		if s.moved() || give() != nil { // unplugged: open whatever Windows uses now
			return nil
		}
	}
	return nil
}

// listenHere gives what this PC is playing.
func listenHere(give func([]byte), stop <-chan struct{}) error {
	out := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		out <- soundThread(func() error {
			hurryThread()
			return listenOn(give, stop)
		})
	}()
	return <-out
}

func listenOn(give func([]byte), stop <-chan struct{}) error {
	s, err := openSpeakers(listenFlow, listenFlags, 200, &iidCapture)
	if err != nil {
		logf("sound: %v", err)
		if f, ok := err.(failed); ok && f.hr != 0x80070490 { // there are some, so it's something else
			return fmt.Errorf("No sound: Windows there says %08X while %s.", f.hr, f.what)
		}
		return errNoSound
	}
	defer s.close()
	if hr := s.client.call(10); bad(hr) {
		logf("sound: starting: %08X", hr)
		return fmt.Errorf("No sound: Windows there says %08X while starting.", hr)
	}
	give(nil) // it works
	var all []byte
	for !over(stop) {
		// Nothing rings while nothing plays, so it looks now and then as well.
		windows.WaitForSingleObject(s.bell, 10)
		if s.moved() {
			return nil
		}
		all = all[:0]
		for len(all) < 1<<16 {
			var from unsafe.Pointer
			var n, flags uint32
			hr := s.service.call(3, uintptr(unsafe.Pointer(&from)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&flags)), 0, 0)
			if bad(hr) {
				return nil
			}
			if n == 0 {
				break
			}
			if flags&audSilent != 0 || from == nil {
				all = append(all, make([]byte, 4*n)...)
			} else {
				all = append(all, unsafe.Slice((*byte)(from), 4*n)...)
			}
			if bad(s.service.call(4, uintptr(n))) {
				return nil
			}
		}
		give(all)
	}
	return nil
}

func tellSound(v *visit) { v.send(mSounds) }

// playThere is a connection that only wants to hear this PC. It lasts as long as the same
// PC has its picture open big, so Stop ends the sound too.
func playThere(l *link, from string) {
	logf("%s listens", from)
	missing := 0
	sendSound(l, listenHere, func() bool {
		nowMu.Lock()
		defer nowMu.Unlock()
		for _, v := range now {
			if v.from == from && v.full.Load() {
				missing = 0
				return true
			}
		}
		missing++
		return missing < 3
	}, func(s string) { logf("sound for %s: %s", from, s) })
	logf("%s stopped listening", from)
}
