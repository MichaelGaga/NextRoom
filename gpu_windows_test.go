package main

import (
	"bytes"
	"image"
	"math/rand"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// fakeCard is a pretend desktop duplication on top of a real graphics card: the pictures it
// hands out are real textures, so everything but Windows' own side of it gets used.
type fakeCard struct {
	mu            sync.Mutex
	dev, ctx, tex com
	w, h          int
	px            []byte
	news          []rect
	moves         []rect
	hand          bool   // something new to hand out
	mouse         bool   // only the pointer moved
	lose          uint32 // what the next question answers
	refuse        uint32 // what opening it answers
	turned        uint32
	opened, held  int
	hang          time.Duration
	table         [15]uintptr
	self          *[15]uintptr
}

func (f *fakeCard) paint(r rect, v byte) {
	for y := int(r.T); y < int(r.B); y++ {
		for x := int(r.L); x < int(r.R); x++ {
			o := (y*f.w + x) * 4
			f.px[o], f.px[o+1], f.px[o+2], f.px[o+3] = v, v+byte(x), byte(y), 255
		}
	}
	f.ctx.call(48, uintptr(f.tex.p), 0, 0, uintptr(unsafe.Pointer(&f.px[0])), uintptr(f.w*4), 0)
	f.ctx.call(111) // Flush
}

func useFake(t *testing.T) *fakeCard {
	fac, err := gpuCards()
	if err != nil {
		t.Skip("no graphics here: ", err)
	}
	f := &fakeCard{w: metric(0), h: metric(1)}
	ok := func(uintptr) uintptr { return 1 }
	for i := range f.table {
		f.table[i] = syscall.NewCallback(ok)
	}
	f.self = &f.table
	f.table[2] = syscall.NewCallback(func(uintptr) uintptr { f.mu.Lock(); f.opened--; f.mu.Unlock(); return 0 })
	f.table[7] = syscall.NewCallback(func(_ uintptr, d *duplDesc) uintptr {
		*d = duplDesc{W: uint32(f.w), H: uint32(f.h), Format: bgra, Rotation: 1 + f.turned}
		return 0
	})
	f.table[8] = syscall.NewCallback(func(_, wait uintptr, fi *frameInfo, res *unsafe.Pointer) uintptr {
		end := time.Now().Add(time.Duration(wait) * time.Millisecond)
		time.Sleep(f.hang)
		for {
			f.mu.Lock()
			switch {
			case f.held != 0:
				f.mu.Unlock()
				return 0x887A0001 // asked twice without letting go
			case f.lose != 0:
				hr := f.lose
				f.lose = 0
				f.mu.Unlock()
				return uintptr(hr)
			case f.hand || f.mouse:
				*fi = frameInfo{Frames: 1}
				if f.hand {
					fi.Presented, fi.MetaSize = 5, uint32(len(f.news)*16+len(f.moves)*24)
				}
				f.hand, f.mouse, f.held = false, false, 1
				f.tex.call(1)
				*res = f.tex.p
				f.mu.Unlock()
				return 0
			}
			f.mu.Unlock()
			if !time.Now().Before(end) {
				return hrTimeout
			}
			time.Sleep(time.Millisecond)
		}
	})
	f.table[9] = syscall.NewCallback(func(_, size uintptr, b unsafe.Pointer, n *uint32) uintptr {
		*n = uint32(copy(unsafe.Slice((*rect)(b), size/16), f.news) * 16)
		return 0
	})
	f.table[10] = syscall.NewCallback(func(_, size uintptr, b unsafe.Pointer, n *uint32) uintptr {
		type move struct {
			from point
			to   rect
		}
		out := unsafe.Slice((*move)(b), size/24)
		for i, r := range f.moves {
			out[i] = move{point{1, 2}, r}
		}
		*n = uint32(len(f.moves) * 24)
		return 0
	})
	f.table[14] = syscall.NewCallback(func(uintptr) uintptr { f.mu.Lock(); f.held = 0; f.mu.Unlock(); return 0 })

	dup := syscall.NewCallback(func(_, dev uintptr, out *unsafe.Pointer) uintptr {
		if f.refuse != 0 {
			return uintptr(f.refuse)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.opened != 0 {
			return 0x80070057 // one at a time
		}
		f.opened++
		f.dev = com{*(*unsafe.Pointer)(unsafe.Pointer(&dev))}
		f.dev.call(40, uintptr(unsafe.Pointer(&f.ctx.p)))
		td := textureDesc{W: uint32(f.w), H: uint32(f.h), Mips: 1, Array: 1, Format: bgra, Samples: 1, Bind: 8}
		f.dev.call(5, uintptr(unsafe.Pointer(&td)), 0, uintptr(unsafe.Pointer(&f.tex.p)))
		if f.px == nil {
			f.px = make([]byte, f.w*f.h*4)
			rand.New(rand.NewSource(3)).Read(f.px)
		}
		f.paint(rect{}, 0)
		f.hand, f.held, f.news = true, 0, nil
		*out = unsafe.Pointer(&f.self)
		return 0
	})
	// Swap the one function in the real screen's table.
	var card, out com
	fac.call(12, 0, uintptr(unsafe.Pointer(&card.p)))
	if card.p == nil || bad(card.call(7, 0, uintptr(unsafe.Pointer(&out.p)))) {
		t.Skip("no screen on a graphics card here")
	}
	o1, err := out.as(&iidOutput1)
	if err != nil {
		t.Skip(err)
	}
	slot := &(*(**[23]uintptr)(o1.p))[22]
	var old uint32
	if err := windows.VirtualProtect(uintptr(unsafe.Pointer(slot)), 8, windows.PAGE_READWRITE, &old); err != nil {
		t.Fatal(err)
	}
	was := *slot
	*slot = dup
	keep = append(keep, f)
	mark := filepath.Join(t.TempDir(), "graphics.txt")
	gpuMark = func() string { return mark }
	t.Cleanup(func() { *slot = was })
	return f
}

var keep []any

func up(t *testing.T, s *screen) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, _, _, err := s.shoot(); err != nil {
			t.Fatal(err)
		}
		if s.g != nil && s.g.up {
			return
		}
		if time.Now().After(end) {
			t.Fatal("never came up: ", s.why)
		}
	}
}

func TestGraphicsCard(t *testing.T) {
	f := useFake(t)
	s := &screen{}
	defer s.close()
	same := func(what string) {
		t.Helper()
		px, w, h, err := s.shoot()
		if err != nil || w != f.w || h != f.h || !bytes.Equal(px, f.px) {
			t.Fatal(what, err, w, h, s.how())
		}
	}
	up(t, s)
	if _, err := os.Stat(gpuMark()); err != nil {
		t.Error("nothing says it's being tried")
	}
	same("first")
	// Nothing new: the wait lasts as long as asked.
	start := time.Now()
	if _, ok := s.wait(80 * time.Millisecond); !ok || time.Since(start) < 70*time.Millisecond {
		t.Error("wait", ok, time.Since(start))
	}
	same("nothing new")
	// Small changes: only those parts are fetched, and the wait ends at once.
	for i, r := range []rect{{10, 10, 60, 40}, {100, 200, 400, 260}, {int32(f.w) - 5, int32(f.h) - 5, int32(f.w), int32(f.h)}} {
		go func() {
			time.Sleep(20 * time.Millisecond)
			f.mu.Lock()
			f.paint(r, byte(i*40+9))
			f.news, f.moves, f.hand = []rect{r}, nil, true
			if i == 1 {
				f.news, f.moves = nil, []rect{r}
			}
			f.mu.Unlock()
		}()
		start = time.Now()
		if _, ok := s.wait(2 * time.Second); !ok || time.Since(start) > 700*time.Millisecond {
			t.Error("a change should end the wait", ok, time.Since(start))
		}
		same("small change")
	}
	// It takes Windows' word for which part changed.
	f.paint(rect{0, 0, 9, 9}, 77)
	f.news, f.moves, f.hand = []rect{{20, 20, 30, 30}}, nil, true
	s.g.next(0)
	if s.g.px[1] == 77 && s.g.px[0] == 77 {
		t.Error("fetched more than it had to")
	}
	time.Sleep(1100 * time.Millisecond) // but fetches all of it now and then
	f.hand = true
	same("all of it")
	f.mouse = true
	start = time.Now()
	if _, ok := s.wait(time.Second); !ok || time.Since(start) > 500*time.Millisecond {
		t.Error("the pointer should end the wait too")
	}
	time.Sleep(2300 * time.Millisecond)
	same("later")
	if _, err := os.Stat(gpuMark()); err == nil {
		t.Error("it has proved itself by now")
	}
	// Windows takes it back: the picture keeps coming, and it's soon in use again.
	f.lose = 0x887A0026
	if px, _, _, err := s.shoot(); err != nil || len(px) != f.w*f.h*4 || s.how() == "graphics card" {
		t.Error("no picture when it was taken back", err, s.how())
	}
	up(t, s)
	same("again")
	s.close()
	time.Sleep(200 * time.Millisecond)
	if f.opened != 0 {
		t.Error("not let go of", f.opened)
	}
}

func TestGraphicsCardRefuses(t *testing.T) {
	f := useFake(t)
	try := func(name string) {
		s := &screen{}
		defer s.close()
		for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			start := time.Now()
			if px, _, _, err := s.shoot(); err != nil || len(px) == 0 || time.Since(start) > 600*time.Millisecond {
				t.Fatal(name, err, time.Since(start))
			}
			if _, ok := s.wait(0); ok {
				t.Fatal(name, "it isn't in use")
			}
		}
		t.Log(name, "->", s.how())
	}
	f.refuse = 0x80004001
	try("not there")
	f.refuse, f.turned = 0, 1
	try("turned screen")
	f.turned = 0
	os.WriteFile(gpuMark(), []byte(version+" 2"), 0o600)
	try("stopped it twice")
	os.Remove(gpuMark())
	s := &screen{}
	defer s.close()
	up(t, s)
	gpuWait = 300 * time.Millisecond
	defer func() { gpuWait = 2 * time.Second }()
	f.hang = 900 * time.Millisecond
	start := time.Now()
	if px, _, _, err := s.shoot(); err != nil || len(px) == 0 || time.Since(start) > 800*time.Millisecond {
		t.Error("stuck", err, time.Since(start))
	}
	t.Log("hangs ->", s.how())
	time.Sleep(time.Second)
}

func TestDrawSpeed(t *testing.T) {
	d := &device{}
	d.pic = canvas{w: 1920, h: 1080, px: make([]byte, 1920*1080*4), news: make([][2]int, 17)}
	rand.New(rand.NewSource(1)).Read(d.pic.px)
	scr, _, _ := pGetDC.Call(0)
	mem, _, _ := pCreateCompatibleDC.Call(scr)
	bmp, _, _ := pCompatibleBitmap.Call(scr, 1366, 768)
	pSelectObject.Call(mem, bmp)
	timed := func(f func()) time.Duration {
		start := time.Now()
		for i := 0; i < 10; i++ {
			f()
		}
		return time.Since(start) / 10
	}
	t.Log("before", timed(func() { d.draw(mem, 0, 0, 1366, 768) }))
	t.Log("all new", timed(func() { d.pic.touch(image.Rect(0, 0, 1920, 1080)); d.drawFast(mem, 0, 0, 1366, 768) }))
	t.Log("typing", timed(func() { d.pic.touch(image.Rect(256, 512, 320, 576)); d.drawFast(mem, 0, 0, 1366, 768) }))
}
