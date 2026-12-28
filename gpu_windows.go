package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The graphics card already holds a finished copy of the screen. This asks Windows for it
// ("desktop duplication"), which is far quicker than copying the screen piece by piece,
// says exactly which parts changed, and wakes us the moment something does.
//
// It runs on a thread of its own that is thrown away whenever Windows moves to another
// desktop, so the thread that follows the lock screen never has anything stuck to it.
// Whatever goes wrong here, the ordinary way of copying in camera carries on.

var (
	dxgi            = windows.NewLazySystemDLL("dxgi.dll")
	d3d11           = windows.NewLazySystemDLL("d3d11.dll")
	pCreateFactory  = dxgi.NewProc("CreateDXGIFactory1")
	pCreateD3D      = d3d11.NewProc("D3D11CreateDevice")
	iidFactory1     = windows.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	iidOutput1      = windows.GUID{Data1: 0x00cddea8, Data2: 0x939b, Data3: 0x4b83, Data4: [8]byte{0xa3, 0x40, 0xa6, 0x85, 0x22, 0x66, 0x66, 0xcc}}
	iidTexture      = windows.GUID{Data1: 0x6f15aaf2, Data2: 0xd208, Data3: 0x4e89, Data4: [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}}
	errGPUSlow      = errors.New("the graphics card stopped answering")
	errNoFirst      = errors.New("the graphics card sent no picture")
	errOtherPicture = errors.New("the graphics card's picture has another shape")
	gpuWait         = 2 * time.Second
)

const (
	hrTimeout  = 0x887A0027
	bgra       = 87
	comRelease = 2
	comQuery   = 0
)

// com is a Windows object: a pointer to a table of functions.
type com struct{ p unsafe.Pointer }

type failed struct {
	what string
	hr   uint32
}

func (f failed) Error() string { return fmt.Sprintf("%s: %08X", f.what, f.hr) }

//go:uintptrescapes
func (c com) call(i int, args ...uintptr) uint32 {
	var a [10]uintptr
	a[0] = uintptr(c.p)
	n := 1 + copy(a[1:], args)
	r, _, _ := syscall.SyscallN((*(**[128]uintptr)(c.p))[i], a[:n]...)
	return uint32(r)
}

func (c *com) free() {
	if c.p != nil {
		c.call(comRelease)
		c.p = nil
	}
}

func bad(hr uint32) bool { return int32(hr) < 0 }

func (c com) as(id *windows.GUID) (com, error) {
	var out com
	if hr := c.call(comQuery, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(&out.p))); bad(hr) {
		return com{}, failed{"another side of it", hr}
	}
	return out, nil
}

// gpuCards is where the list of graphics cards starts.
func gpuCards() (com, error) {
	var f com
	if err := pCreateFactory.Find(); err != nil {
		return f, err
	}
	if err := pCreateD3D.Find(); err != nil {
		return f, err
	}
	r, _, _ := pCreateFactory.Call(uintptr(unsafe.Pointer(&iidFactory1)), uintptr(unsafe.Pointer(&f.p)))
	if bad(uint32(r)) {
		return com{}, failed{"graphics", uint32(r)}
	}
	return f, nil
}

type outputDesc struct {
	Name     [32]uint16
	Area     rect
	Attached int32
	Rotation uint32
	Monitor  uintptr
}

type duplDesc struct {
	W, H       uint32
	Hz         [2]uint32
	Format     uint32
	Order, Fit uint32
	Rotation   uint32
	InMemory   int32
}

type textureDesc struct {
	W, H, Mips, Array, Format, Samples, Quality, Usage, Bind, CPU, Misc uint32
}

type frameInfo struct {
	Presented, Mouse       int64
	Frames                 uint32
	Coalesced, Masked      int32
	Pointer                point
	Visible                int32
	MetaSize, PointerShape uint32
}

type box struct{ Left, Top, Front, Right, Bottom, Back uint32 }

type mapped struct {
	Data       unsafe.Pointer
	Row, Depth uint32
}

// dupe is the open connection to the graphics card. Only its own thread touches it.
type dupe struct {
	dev, ctx, dup, stage com
	w, h                 int
	px                   []byte
	meta                 []byte
	first                bool // nothing has arrived yet
	whole                time.Time
	held                 bool
	spent                time.Duration // on fetching the last picture, waiting left out
}

func openDupe(w, h int) (d *dupe, err error) {
	d = &dupe{w: w, h: h, first: true}
	defer func() {
		if err != nil {
			d.close()
		}
	}()
	f, err := gpuCards()
	if err != nil {
		return d, err
	}
	defer f.free()
	// The main screen starts at 0,0. It has to be the card that this screen is plugged into.
	for i := uintptr(0); i < 16; i++ {
		var card com
		if bad(f.call(12, i, uintptr(unsafe.Pointer(&card.p)))) {
			break
		}
		for o := uintptr(0); o < 16; o++ {
			var out com
			if bad(card.call(7, o, uintptr(unsafe.Pointer(&out.p)))) {
				break
			}
			var od outputDesc
			hr := out.call(7, uintptr(unsafe.Pointer(&od)))
			if !bad(hr) && od.Attached != 0 && od.Area.L == 0 && od.Area.T == 0 {
				err := d.open(card, out)
				out.free()
				card.free()
				return d, err
			}
			out.free()
		}
		card.free()
	}
	return d, errors.New("the main screen isn't on a graphics card")
}

func (d *dupe) open(card, out com) error {
	r, _, _ := pCreateD3D.Call(uintptr(card.p), 0, 0, 0x20, 0, 0, 7, uintptr(unsafe.Pointer(&d.dev.p)), 0, uintptr(unsafe.Pointer(&d.ctx.p)))
	if bad(uint32(r)) {
		return failed{"graphics card", uint32(r)}
	}
	o1, err := out.as(&iidOutput1)
	if err != nil {
		return err
	}
	defer o1.free()
	if hr := o1.call(22, uintptr(d.dev.p), uintptr(unsafe.Pointer(&d.dup.p))); bad(hr) {
		return failed{"screen copy", hr}
	}
	var dd duplDesc
	d.dup.call(7, uintptr(unsafe.Pointer(&dd)))
	if dd.Rotation > 1 || int(dd.W) != d.w || int(dd.H) != d.h {
		return errOtherPicture
	}
	td := textureDesc{W: dd.W, H: dd.H, Mips: 1, Array: 1, Format: bgra, Samples: 1, Usage: 3, CPU: 0x20000}
	if hr := d.dev.call(5, uintptr(unsafe.Pointer(&td)), 0, uintptr(unsafe.Pointer(&d.stage.p))); bad(hr) {
		return failed{"room for the picture", hr}
	}
	d.px = make([]byte, d.w*d.h*4)
	return nil
}

func (d *dupe) close() {
	d.release()
	d.stage.free()
	d.dup.free()
	d.ctx.free()
	d.dev.free()
}

func (d *dupe) release() {
	if d.held {
		d.dup.call(14)
		d.held = false
	}
}

// next waits until the screen or the pointer changes, and brings px up to date.
func (d *dupe) next(wait time.Duration) error {
	d.spent = 0
	d.release() // held until now, so Windows needn't keep a second copy up to date
	var fi frameInfo
	var res com
	hr := d.dup.call(8, uintptr(wait.Milliseconds()), uintptr(unsafe.Pointer(&fi)), uintptr(unsafe.Pointer(&res.p)))
	if hr == hrTimeout {
		return nil
	}
	if bad(hr) {
		return failed{"next picture", hr}
	}
	d.held = true
	defer res.free()
	if fi.Presented == 0 {
		return nil
	}
	now := time.Now()
	tex, err := res.as(&iidTexture)
	if err != nil {
		return err
	}
	defer tex.free()
	var td textureDesc
	tex.call(10, uintptr(unsafe.Pointer(&td)))
	if int(td.W) != d.w || int(td.H) != d.h || td.Format != bgra {
		return errOtherPicture
	}
	parts := d.changed(fi)
	if d.first || parts == nil || now.Sub(d.whole) > time.Second {
		parts, d.whole = []rect{{0, 0, int32(d.w), int32(d.h)}}, now
		d.ctx.call(47, uintptr(d.stage.p), uintptr(tex.p))
	} else {
		for _, r := range parts {
			b := box{uint32(r.L), uint32(r.T), 0, uint32(r.R), uint32(r.B), 1}
			d.ctx.call(46, uintptr(d.stage.p), 0, uintptr(r.L), uintptr(r.T), 0, uintptr(tex.p), 0, uintptr(unsafe.Pointer(&b)))
		}
	}
	var m mapped
	if hr := d.ctx.call(14, uintptr(d.stage.p), 0, 1, 0, uintptr(unsafe.Pointer(&m))); bad(hr) {
		return failed{"reading the picture", hr}
	}
	defer d.ctx.call(15, uintptr(d.stage.p), 0)
	if m.Data == nil || int(m.Row) < d.w*4 {
		return errOtherPicture
	}
	from := unsafe.Slice((*byte)(m.Data), int(m.Row)*(d.h-1)+d.w*4)
	for _, r := range parts {
		l, n := int(r.L)*4, int(r.R-r.L)*4
		line := func(y int) { copy(d.px[y*d.w*4+l:][:n], from[y*int(m.Row)+l:]) }
		if n*int(r.B-r.T) < 1<<20 {
			for y := int(r.T); y < int(r.B); y++ {
				line(y)
			}
			continue
		}
		t, rows := int(r.T), int(r.B-r.T)
		spread((rows+63)/64, func(i int) {
			for y := t + i*64; y < t+min((i+1)*64, rows); y++ {
				line(y)
			}
		})
	}
	d.first, d.spent = false, time.Since(now)
	return nil
}

// changed lists the parts that are new since the last picture. nil means all of it.
func (d *dupe) changed(fi frameInfo) []rect {
	if fi.MetaSize == 0 {
		return nil
	}
	if len(d.meta) < int(fi.MetaSize) {
		d.meta = make([]byte, fi.MetaSize+1024)
	}
	var out []rect
	var n uint32
	if bad(d.dup.call(10, uintptr(len(d.meta)), uintptr(unsafe.Pointer(&d.meta[0])), uintptr(unsafe.Pointer(&n)))) || int(n) > len(d.meta) {
		return nil
	}
	for i := 0; i+24 <= int(n); i += 24 { // where it came from (a point), then where it is now
		out = append(out, *(*rect)(unsafe.Pointer(&d.meta[i+8])))
	}
	if bad(d.dup.call(9, uintptr(len(d.meta)), uintptr(unsafe.Pointer(&d.meta[0])), uintptr(unsafe.Pointer(&n)))) || int(n) > len(d.meta) {
		return nil
	}
	for i := 0; i+16 <= int(n); i += 16 {
		out = append(out, *(*rect)(unsafe.Pointer(&d.meta[i])))
	}
	area := 0
	good := out[:0]
	for _, r := range out {
		r = rect{max(r.L, 0), max(r.T, 0), min(r.R, int32(d.w)), min(r.B, int32(d.h))}
		if r.L < r.R && r.T < r.B {
			area += int(r.R-r.L) * int(r.B-r.T)
			good = append(good, r)
		}
	}
	if len(good) == 0 || len(good) > 200 || area > d.w*d.h/2 {
		return nil
	}
	return good
}

// gpu runs a dupe on its own thread.
type gpu struct {
	ask   chan time.Duration
	say   chan gpuSay
	ready chan error // one answer: nil once the first picture is in px
	quit  chan struct{}
	gone  chan struct{} // closed once it has let go of the card
	px    []byte
	w, h  int
	up    bool
}

type gpuSay struct {
	spent time.Duration
	err   error
}

// startGPU opens the card once the one before it, if any, has let go.
func startGPU(w, h int, before chan struct{}) *gpu {
	g := &gpu{ask: make(chan time.Duration), say: make(chan gpuSay, 1), ready: make(chan error, 1), quit: make(chan struct{}), gone: make(chan struct{}), w: w, h: h}
	go func() {
		defer close(g.gone)
		runtime.LockOSThread() // never unlocked: the thread ends with this
		if before != nil {
			select {
			case <-before:
			case <-time.After(gpuWait):
			}
		}
		var on desk
		if err := on.follow(); err != nil {
			g.ready <- err
			return
		}
		d, err := openDupe(w, h)
		if err != nil {
			g.ready <- err
			return
		}
		defer d.close()
		for start := time.Now(); d.first; {
			if err := d.next(100 * time.Millisecond); err != nil {
				g.ready <- err
				return
			}
			select {
			case <-g.quit:
				return
			default:
			}
			if d.first && time.Since(start) > gpuWait {
				g.ready <- errNoFirst
				return
			}
		}
		g.px = d.px
		g.ready <- nil
		for {
			select {
			case <-g.quit:
				return
			case wait := <-g.ask:
				err := d.next(wait)
				g.say <- gpuSay{d.spent, err}
				if err != nil {
					return
				}
			}
		}
	}()
	return g
}

func (g *gpu) next(wait time.Duration) (spent time.Duration, err error) {
	late := time.NewTimer(wait + gpuWait)
	defer late.Stop()
	select {
	case g.ask <- wait:
	case <-late.C:
		return 0, errGPUSlow
	}
	select {
	case s := <-g.say:
		return s.spent, s.err
	case <-late.C:
		return 0, errGPUSlow
	}
}

// screen is the real source: this PC's main screen, whichever desktop it's showing.
type screen struct {
	d     desk
	cam   camera
	g     *gpu
	gone  chan struct{} // the last one's
	upAt  time.Time
	after time.Time // don't try the graphics card again before this
	rest  time.Duration
	why   string // why the graphics card isn't in use
	fresh bool   // wait has already fetched the newest picture
	guard gpuGuard
}

func (s *screen) follow() (string, error) {
	was := s.d.name
	if err := s.d.follow(); err != nil {
		return "", err
	}
	if was != "" && was != s.d.name {
		s.drop(nil)
		s.after, s.rest = time.Time{}, 0
	}
	return string([]byte{locked(session)}) + s.d.name, nil
}

// drop lets go of the graphics card, and says when to try it again.
func (s *screen) drop(err error) {
	if s.g != nil {
		close(s.g.quit)
		s.gone, s.g = s.g.gone, nil
	}
	s.fresh = false
	if err != nil {
		if why := err.Error(); why != s.why {
			s.why = why
			logf("graphics card: %s", why)
		}
		s.rest = min(max(s.rest*2, 250*time.Millisecond), time.Minute)
		s.after = time.Now().Add(s.rest)
		var f failed
		if errors.As(err, &f) && f.what == "next picture" && s.rest <= 500*time.Millisecond {
			s.after = time.Time{} // Windows takes it back when the screen changes size or a game starts: just ask again
		}
	}
}

func (s *screen) shoot() ([]byte, int, int, error) {
	w, h := metric(0), metric(1)
	if s.g != nil && (s.g.w != w || s.g.h != h) {
		s.drop(nil)
		s.after = time.Time{}
	}
	if s.g == nil && time.Now().After(s.after) && w > 0 && h > 0 {
		if s.guard.start() {
			s.g = startGPU(w, h, s.gone)
		} else {
			s.why, s.after = "it stopped this app twice, so it's left alone", time.Now().Add(time.Hour)
		}
	}
	if s.g != nil && !s.g.up {
		select {
		case err := <-s.g.ready:
			if err != nil {
				s.guard.fine()
				s.drop(err)
				break
			}
			s.g.up, s.fresh, s.why, s.upAt = true, true, "", time.Now()
			logf("graphics card: copying the screen")
		default: // the ordinary way until it's ready, so nobody waits for it
		}
	}
	if s.g != nil && s.g.up {
		if !s.fresh {
			if _, err := s.g.next(0); err != nil {
				s.drop(err)
				return s.plain()
			}
		}
		s.guard.ran()
		s.fresh = false
		if s.rest > 0 && time.Since(s.upAt) > 30*time.Second {
			s.rest = 0
		}
		return s.g.px, w, h, nil
	}
	return s.plain()
}

func (s *screen) plain() ([]byte, int, int, error) {
	err := s.cam.shoot()
	return s.cam.px, s.cam.w, s.cam.h, err
}

// wait returns as soon as the screen or the pointer changes, or after most. It says false
// if it can't tell.
func (s *screen) wait(most time.Duration) (time.Duration, bool) {
	if s.g == nil || !s.g.up {
		return 0, false
	}
	spent, err := s.g.next(most)
	if err != nil {
		s.drop(err)
		return 0, true
	}
	s.fresh = true
	return spent, true
}

func (s *screen) how() string {
	if s.g != nil && s.g.up {
		return "graphics card"
	}
	if s.why == "" {
		return "the ordinary way"
	}
	return "the ordinary way, because: " + s.why
}

func (s *screen) close() { s.drop(nil); s.guard.fine(); s.cam.close() }

// gpuGuard remembers, in a small file, that the graphics card is being tried. If its driver
// takes this app down twice, the next starts copy the ordinary way for a day.
type gpuGuard struct {
	on    bool
	since time.Time
}

// gpuTrying counts the screens that are trying it now. They share one mark, so several
// connections at once don't look like several crashes.
var gpuTrying struct {
	sync.Mutex
	n int
}

var gpuMark = func() string { return filepath.Join(secretDir(), "graphics.txt") }

func (g *gpuGuard) start() bool {
	if g.on {
		return true
	}
	gpuTrying.Lock()
	defer gpuTrying.Unlock()
	if gpuTrying.n == 0 {
		n := 0
		if i, err := os.Stat(gpuMark()); err == nil && time.Since(i.ModTime()) < 24*time.Hour {
			if b, err := os.ReadFile(gpuMark()); err == nil {
				if v, c, ok := strings.Cut(strings.TrimSpace(string(b)), " "); ok && v == version {
					n, _ = strconv.Atoi(c)
				}
			}
		}
		if n >= 2 {
			return false
		}
		os.WriteFile(gpuMark(), []byte(version+" "+strconv.Itoa(n+1)), 0o600)
	}
	gpuTrying.n++
	g.on, g.since = true, time.Now()
	return true
}

// ran is called for every picture. After a few seconds of them the card has proved itself.
func (g *gpuGuard) ran() {
	if g.on && time.Since(g.since) > 3*time.Second {
		g.fine()
	}
}

func (g *gpuGuard) fine() {
	if !g.on {
		return
	}
	g.on = false
	gpuTrying.Lock()
	if gpuTrying.n--; gpuTrying.n == 0 {
		os.Remove(gpuMark())
	}
	gpuTrying.Unlock()
}
