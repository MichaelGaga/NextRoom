package main

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"math/rand"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pretend is a 1920x1080 screen that text scrolls on and a video plays in.
type pretend struct {
	mu    sync.Mutex
	w, h  int
	px    []byte
	video []byte
	n     int
	mode  atomic.Value
	state string
	cost  time.Duration // what copying the real screen takes
}

func newPretend(mode string) *pretend {
	p := &pretend{w: 1920, h: 1080, state: "\x00Default", cost: 12 * time.Millisecond}
	p.mode.Store(mode)
	p.px = make([]byte, p.w*p.h*4)
	r := rand.New(rand.NewSource(1))
	for y := 0; y < p.h; y++ {
		for x := 0; x < p.w; x++ {
			v := byte(250)
			if y%18 < 12 && x%9 < 7 && r.Intn(3) == 0 {
				v = 30
			}
			o := (y*p.w + x) * 4
			p.px[o], p.px[o+1], p.px[o+2] = v, v, v
		}
	}
	p.video = make([]byte, (1280+256)*720*4) // smooth, noisy like film
	for y := 0; y < 720; y++ {
		for x := 0; x < 1536; x++ {
			o := (y*1536 + x) * 4
			g := r.Intn(14)
			p.video[o], p.video[o+1], p.video[o+2] = byte(x/8+g), byte(y/4+g), byte((x+y)/9+g)
		}
	}
	return p
}
func (p *pretend) follow() (string, error)   { return p.state, nil }
func (p *pretend) pointer() (byte, int, int) { return 1, 0, 0 }
func (p *pretend) close()                    {}
func (p *pretend) shoot() ([]byte, int, int, error) {
	start := time.Now()
	p.n++
	switch p.mode.Load() {
	case "scroll": // a page scrolling in most of the screen
		s := p.w * 4
		top := append([]byte{}, p.px[100*s:118*s]...)
		copy(p.px[100*s:982*s], p.px[118*s:1000*s])
		copy(p.px[982*s:1000*s], top)
	case "video":
		for y := 0; y < 720; y++ {
			o := (y*1536 + p.n*4%256) * 4
			copy(p.px[((y+100)*p.w+300)*4:], p.video[o:o+1280*4])
		}
	case "typing":
		o := ((p.h-300)*p.w + 200 + p.n*9%600) * 4
		p.px[o] ^= 0xFF
		p.px[len(p.px)-400] ^= 0xFF // and a clock in the far corner
	}
	time.Sleep(p.cost - time.Since(start))
	return p.px, p.w, p.h, nil
}

// slow passes data along with a delay and a speed limit, like Wi-Fi.
func slow(t testing.TB, to string, lag time.Duration, mbit float64) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	pipe := func(a, b net.Conn) {
		type chunk struct {
			d  []byte
			at time.Time
		}
		ch := make(chan chunk, 4096)
		go func() {
			for c := range ch {
				time.Sleep(time.Until(c.at))
				if _, err := b.Write(c.d); err != nil {
					a.Close()
				}
			}
			b.Close()
		}()
		free := time.Now()
		for {
			b := make([]byte, 16<<10)
			n, err := a.Read(b)
			if err != nil {
				close(ch)
				return
			}
			if now := time.Now(); free.Before(now) {
				free = now
			}
			free = free.Add(time.Duration(float64(n*8) / mbit * 1000))
			time.Sleep(time.Until(free))
			ch <- chunk{b[:n], free.Add(lag)}
		}
	}
	go func() {
		for {
			a, err := ln.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", to)
			if err != nil {
				a.Close()
				continue
			}
			go pipe(a, b)
			go pipe(b, a)
		}
	}()
	return ln.Addr().String()
}

type pretendPC struct {
	addr    string
	mu      sync.Mutex
	v       *visit
	keys    atomic.Int32
	calls   atomic.Int32
	napping atomic.Bool
	waker   *waker
	door    *door
	list    []pass // allowed
	asks    chan string
	says    int
	slow    time.Duration
	place   place // for files
	saw     func(v *visit, k byte, b []byte)
	plays   microphone // what it's playing
}

func startPC(t testing.TB, ip, pw, name string, id byte, src func() source) *pretendPC {
	ln, err := net.Listen("tcp", ip+":0")
	if ip != "127.0.0.1" {
		ln, err = net.Listen("tcp", fmt.Sprintf("%s:%d", ip, port))
	}
	if err != nil && strings.HasPrefix(ip, "10.") {
		t.Skip("this computer doesn't have the address ", ip)
	}
	if err != nil {
		t.Fatal(err)
	}
	p := &pretendPC{addr: ln.Addr().String()}
	t.Cleanup(func() {
		ln.Close()
		p.mu.Lock()
		if p.v != nil {
			p.v.end()
		}
		p.mu.Unlock()
	})
	salt := randomBytes(16)
	key := passwordKey(pw, salt)
	cfg, _ := serverTLS()
	g := newGuard()
	about := info([]byte{id}, name)
	dr := newDoor(cfg, key, salt, about, g)
	p.door, p.asks, p.says = dr, make(chan string, 9), saidYes
	dr.find = func(id string) []byte { p.mu.Lock(); defer p.mu.Unlock(); return findPass(p.list, id) }
	dr.room = func() bool { p.mu.Lock(); defer p.mu.Unlock(); return len(p.list) < maxAllow }
	dr.keep = func(n pass) error { p.mu.Lock(); defer p.mu.Unlock(); p.list = admit(p.list, n); return nil }
	dr.ask = func(who, ip, code string, gone <-chan struct{}) int {
		p.asks <- who + " " + code
		if p.says == stillAsking {
			<-gone
			p.asks <- "gone"
			return nobodyCame
		}
		time.Sleep(p.slow)
		return p.says
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.calls.Add(1)
			if p.napping.Load() { // nobody home
				c.Close()
				continue
			}
			go func(c net.Conn, cfg *tls.Config) {
				l, err := dr.accept(c)
				if err != nil {
					c.Close()
					return
				}
				k, b, err := l.read(256, 6*time.Second)
				if err != nil {
					c.Close()
					return
				}
				if k == cFiles && p.place.desktop != "" {
					l.send(mFiles, []byte{0})
					ir, iw := io.Pipe()
					or, ow := io.Pipe()
					go func() { serveFiles(ir, ow, p.place); ow.Close(); ir.Close() }()
					relay(l, iw, or, func() { ir.Close() })
					l.c.Close()
					return
				}
				if k == cSound && p.plays != nil {
					sendSound(l, p.plays, func() bool { return true }, func(string) {})
					return
				}
				v := newVisit(l, "x")
				if p.plays != nil {
					v.send(mSounds)
				}
				v.common(k, b)
				if p.waker != nil {
					b, _ := json.Marshal(p.waker)
					v.send(mWaker, b)
				}
				p.mu.Lock()
				p.v = v
				p.mu.Unlock()
				go film(v, src(), func(string) {})
				for {
					k, b, err := v.read(maxClip, 6*time.Second)
					if err != nil {
						v.end()
						return
					}
					if k == cSleep && p.waker != nil {
						p.napping.Store(true)
						v.end()
						return
					}
					if p.saw != nil {
						p.saw(v, k, b)
					}
					if !v.common(k, b) && k == cKey {
						p.keys.Add(1)
						v.busy()
					}
				}
			}(c, cfg)
		}
	}()
	return p
}

func connect(t testing.TB, addr, pw string) (*device, *link, *queue) {
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	l, err := prove(raw, pw)
	if err != nil {
		t.Fatal(err)
	}
	d := newDevice(addr, pw)
	d.full = true
	q := newQueue(l)
	q.put(cView, []byte{1})
	go d.listen(l, q)
	t.Cleanup(func() { l.c.Close(); q.stop() })
	return d, l, q
}

func TestSpeed(t *testing.T) {
	for _, n := range []struct {
		name string
		lag  time.Duration
		mbit float64
	}{{"cable", 300 * time.Microsecond, 900}, {"wifi", 4 * time.Millisecond, 80}} {
		for _, mode := range []string{"typing", "scroll", "video"} {
			p := startPC(t, "127.0.0.1", "abcd", "x", 1, func() source { return newPretend(mode) })
			d, l, _ := connect(t, slow(t, p.addr, n.lag, n.mbit), "abcd")
			time.Sleep(3500 * time.Millisecond)
			d.mu.Lock()
			t.Logf("%-5s %-6s %3.0f pictures/s, %3d ms behind (copy %d, pack %d, rest %d), %5.1f Mbit/s, quality %d", n.name, mode, d.fps, d.copy+d.pack+d.behind, d.copy, d.pack, d.behind, d.mbit, d.quality)
			d.mu.Unlock()
			l.c.Close()
		}
	}
}

// What arrives must end up exactly right once the screen holds still, or near enough for photos.
func TestSharpens(t *testing.T) {
	src := newPretend("video")
	p := startPC(t, "127.0.0.1", "abcd", "x", 1, func() source { return src })
	d, _, _ := connect(t, p.addr, "abcd")
	time.Sleep(time.Second)
	src.mode.Store("still")
	time.Sleep(4 * time.Second)
	d.mu.Lock()
	defer d.mu.Unlock()
	worst, sum, exact := 0, 0, true
	for i := range src.px {
		if i%4 == 3 {
			continue
		}
		e := abs(int(src.px[i]) - int(d.pic.px[i]))
		worst, sum = max(worst, e), sum+e
		if x, y := i/4%1920, i/4/1920; (y < 64 || y >= 896 || x < 256 || x >= 1600) && e != 0 {
			exact = false
		}
	}
	if !exact {
		t.Error("text isn't exact")
	}
	if avg := float64(sum) / float64(len(src.px)*3/4); avg > 2.5 || worst > 60 {
		t.Error("photo is off:", avg, worst)
	}
}

func TestMini(t *testing.T) {
	p := startPC(t, "127.0.0.1", "abcd", "x", 1, func() source { return newPretend("video") })
	d, _, q := connect(t, p.addr, "abcd")
	time.Sleep(300 * time.Millisecond)
	q.put(cView, []byte{0})
	time.Sleep(2500 * time.Millisecond)
	d.mu.Lock()
	t.Logf("mini %dx%d, %.0f a second, %.2f Mbit/s", d.pic.w, d.pic.h, d.fps, d.mbit)
	if d.pic.w != 480 || d.pic.h != 270 || d.fps > 6 || d.fps < 2 || d.mbit > 3 {
		t.Error("mini window costs too much")
	}
	d.mu.Unlock()
	q.put(cView, []byte{1})
	start := time.Now()
	for w := 0; w != 1920; time.Sleep(5 * time.Millisecond) {
		d.mu.Lock()
		w = d.pic.w
		d.mu.Unlock()
		if time.Since(start) > 3*time.Second { // slow only when the test machine is
			t.Fatal("didn't go back to full size")
		}
	}
	t.Logf("back to full size in %d ms", time.Since(start).Milliseconds())
}

// Scrolls, jumps and edits in random spots: the other side must match exactly every time.
func TestScroll(t *testing.T) {
	r := rand.New(rand.NewSource(5))
	w, h := 700, 500
	base := newPretend("still").px
	px := make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		copy(px[y*w*4:(y+1)*w*4], base[y*1920*4:])
	}
	var m maker
	var c canvas
	moves := 0
	for i := 0; i < 300; i++ {
		x0, x1, y0, y1 := r.Intn(w/2), w/2+r.Intn(w/2), r.Intn(h/3), h/2+r.Intn(h/2)
		dy := r.Intn(121) - 60
		old := append([]byte{}, px...)
		for y := y0; y < y1; y++ {
			if s := y + dy; s >= y0 && s < y1 {
				copy(px[(y*w+x0)*4:(y*w+x1)*4], old[(s*w+x0)*4:(s*w+x1)*4])
			} else {
				for x := x0; x < x0+40; x++ {
					v := byte(r.Intn(2) * 255)
					copy(px[(y*w+x)*4:], []byte{v, v, v, 0})
				}
			}
		}
		px[r.Intn(len(px))] ^= 1
		ps := m.make(px, w, h, 3)
		for _, p := range ps {
			if p.kind == moved {
				moves++
			}
		}
		if _, _, err := c.apply(frame(uint32(i), w, h, ps)); err != nil {
			t.Fatal(i, err)
		}
		for j := range px {
			if m.have[j] != px[j] {
				t.Fatal(i, "its own copy is off at", j%(w*4)/4, j/(w*4))
			}
		}
	}
	if moves < 300 {
		t.Error("hardly any scrolling found:", moves)
	}
	for i := 0; i < 60; i++ {
		c.apply(frame(0, w, h, m.make(px, w, h, 3)))
	}
	bad := 0
	for j := range px {
		if abs(int(c.px[j])-int(px[j])) > 40 {
			bad++
		}
	}
	if bad > len(px)/500 {
		t.Error("picture is off in", bad)
	}
}

func TestBadPictures(t *testing.T) {
	good := frame(1, 100, 100, []piece{{image.Rect(0, 0, 64, 64), exact, zips.New().(interface {
		EncodeAll([]byte, []byte) []byte
	}).EncodeAll(make([]byte, 64*64*4), nil)}})
	var c canvas
	if _, _, err := c.apply(good); err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewSource(2))
	for i := 0; i < 20000; i++ {
		b := append([]byte{}, good[:len(good)-r.Intn(3)*r.Intn(len(good))/3]...)
		for j := 0; j < 1+r.Intn(3) && len(b) > 0; j++ {
			b[r.Intn(len(b))] = byte(r.Intn(256))
		}
		if len(b) > 6 {
			b[4], b[6%len(b)] = 0, 0 // keep the size sensible
		}
		c.apply(b)
	}
}

// Several PCs on their own addresses: found by name, each live, and found again after a move.
func TestSeveral(t *testing.T) {
	var ds []*device
	for i, n := range []string{"Study PC", "Lounge laptop", "Garage PC"} {
		pw := fmt.Sprintf("pass-%d", i)
		p := startPC(t, fmt.Sprintf("127.0.7.%d", i+10), pw, n, byte(i+1), func() source { return newPretend("typing") })
		_ = p
		d := newDevice(fmt.Sprintf("127.0.7.%d", i+10), pw)
		ds = append(ds, d)
		go d.run()
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 160; i++ {
			if ok() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		for _, d := range ds {
			d.mu.Lock()
			t.Log(d.Name, d.Addr, d.live, d.why)
			d.mu.Unlock()
		}
		t.Fatal("never happened:", what)
	}
	live := func(d *device) bool { d.mu.Lock(); defer d.mu.Unlock(); return d.live && d.shown }
	until("all three live", func() bool { return live(ds[0]) && live(ds[1]) && live(ds[2]) })
	if ds[1].Name != "Lounge laptop" || ds[1].pic.w != 480 {
		t.Error(ds[1].Name, ds[1].pic.w)
	}
	f := lookAround([]string{"127.0.7.1"})
	if len(f) != 3 || f[0].name != "Garage PC" || f[1].name != "Lounge laptop" {
		t.Error("search:", f)
	}
	ds[0].view(true)
	until("the first at full size", func() bool { ds[0].mu.Lock(); defer ds[0].mu.Unlock(); return ds[0].pic.w == 1920 })

	bad := newDevice("127.0.7.10", "nope")
	go bad.run()
	until("wrong password noticed", func() bool { bad.mu.Lock(); defer bad.mu.Unlock(); return bad.stuck == "wrong" })
	bad.set(func() { bad.Password, bad.stuck = "pass-0", "" })
	bad.poke()
	until("right password works", func() bool { return live(bad) })

	look.Lock() // pretend the search saw the garage PC at a new address
	look.at, look.seen = time.Now(), []found{{"127.0.7.12", "Garage PC", ds[2].ID}}
	look.Unlock()
	saved := false
	ds[2].changed = func() { saved = true }
	ds[2].mu.Lock()
	ds[2].Addr = "127.0.7.99"
	ds[2].mu.Unlock()
	ds[2].hangUp()
	until("found again after moving", func() bool { return live(ds[2]) && saved && strings.HasSuffix(ds[2].Addr, ".12") })

	ds[1].leave()
	until("disconnected", func() bool {
		ds[1].mu.Lock()
		defer ds[1].mu.Unlock()
		return !ds[1].live && ds[1].why == notConnected
	})
	time.Sleep(300 * time.Millisecond)
	if live(ds[1]) {
		t.Error("it came back by itself")
	}
	ds[1].join()
	until("back when it's pressed", func() bool { return live(ds[1]) })
	for _, d := range append(ds, bad) {
		d.set(func() { d.closed, d.off = true, false })
		d.hangUp()
	}
}
