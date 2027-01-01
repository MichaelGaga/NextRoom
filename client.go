package main

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"strings"
	"sync"
	"time"
)

// A push to GitHub that raises this becomes a release, and every PC updates to it.
var version = "1.11"

// device is one of the PCs this one controls: its live picture and where things stand.
type device struct {
	mu       sync.Mutex
	Addr     string
	Name     string // what it calls itself
	Alias    string // what the person here calls it
	ID       string
	Password string
	secret   string // a saved password that couldn't be read back
	Keep     bool   // remembered on this PC
	Quiet    bool   // the person doesn't want to hear it

	full    bool
	live    bool
	off     bool   // not connected until the person presses it
	closed  bool   // forgotten, or the app is closing
	why     string // what to tell the person when it isn't live
	stuck   string // needs a new password before trying again
	l       *link
	q       *queue
	pic     canvas
	shown   bool // a picture has arrived since connecting
	locked  bool
	shape   byte
	guest   bool // someone else moved the pointer, to:
	px, py  int
	notes   []string
	wake    chan struct{}
	redraw  func(d *device, r image.Rectangle) // zero rectangle: everything about it
	changed func()                             // name, address or number is new, so save it

	frames, bytes      int
	fps, mbit          float64
	since              time.Time
	delay              float64
	copy, pack, behind int
	quality            int
	how                string  // how it copies its screen, in its own words
	drawMS             float64 // putting the picture on this window
	glass              glass

	waker   waker       // how to wake it, saved with it
	dark    bool        // its own screen should be off while we're connected
	screen  screenState // what it says about that; empty if it's too old to
	darkAt  time.Time   // when we last asked
	pad     padState    // whether controllers can work there
	sounds  bool        // it can send its sound
	deaf    string      // why there's none to hear
	pool    *pool       // what's on its way to the speakers here
	views   int         // how often its picture has opened or closed
	shake   [][3]byte   // motors to run here, for the one reading the controllers
	again   time.Time   // when it was told to restart
	asleep  bool        // put to sleep on purpose, so it's left alone
	waking  time.Time   // since when
	unwoken bool        // and it didn't work
	lost    bool        // doesn't answer

	share   bool   // that PC is unlocked, and takes the clipboard and files
	clipSeq uint32 // the clipboard here that it already has
	offer   *offer // files copied there, too big to fetch unasked
	job     *job   // the latest
	jobs    []*job // waiting
	working bool
	got     func(kind byte, b []byte) // the clipboard there changed, or can be shared now
}

var myName = "Another PC"

func newDevice(addr, pw string) *device {
	return &device{Addr: addr, Password: pw, wake: make(chan struct{}, 1), redraw: func(*device, image.Rectangle) {}, changed: func() {}, got: func(byte, []byte) {}}
}

// pictureReady excludes a previous connection's cached frame. Caller holds d.mu.
func (d *device) pictureReady() bool {
	return d.live && d.shown && d.pic.w > 0 && d.pic.h > 0 && len(d.pic.px) > 0
}

func (d *device) label() string {
	if d.Alias != "" {
		return d.Alias
	}
	if d.Name != "" {
		return d.Name
	}
	return d.Addr
}

// call gives it the person's own name for it. Nothing, or the name it has itself, takes that away.
func (d *device) call(name string) {
	name = cleanName([]byte(name))
	if r := []rune(name); len(r) > 40 {
		name = strings.TrimSpace(string(r[:40]))
	}
	d.mu.Lock()
	if name == d.Name {
		name = ""
	}
	d.Alias = name
	d.mu.Unlock()
	d.changed()
}

func (d *device) poke() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *device) set(f func()) {
	d.mu.Lock()
	f()
	d.mu.Unlock()
	d.redraw(d, image.Rectangle{})
}

// run keeps this device connected for as long as it's wanted.
func (d *device) run() {
	fails := 0
	for {
		d.mu.Lock()
		addr, pw, id := d.Addr, d.Password, d.ID
		off, stuck, closed := d.off, d.stuck, d.closed
		if d.asleep {
			off, d.why = true, "Asleep"
		}
		d.mu.Unlock()
		if closed {
			return
		}
		if off || stuck != "" {
			d.redraw(d, image.Rectangle{})
			<-d.wake
			fails = 0
			continue
		}
		l, err := dial(addr, pw)
		wait := time.Duration(0)
		if err != nil {
			fails++
			wait = min(time.Duration(fails)*time.Second, 10*time.Second)
			var lk errLocked
			switch {
			case errors.Is(err, errWrong), errors.Is(err, errGone):
				if id != "" {
					if f, e := askWho(addr); e == nil && f.id != id && d.moved(id) {
						continue // another PC has the old address now
					}
				}
				d.set(func() {
					d.stuck, d.why = "wrong", "Wrong password"
					if _, _, ok := isKey(pw); ok {
						d.stuck, d.why = "gone", "That PC doesn't allow this one any more"
					}
				})
				continue
			case errors.As(err, &lk):
				wait = time.Duration(lk.secs)*time.Second + 500*time.Millisecond
				d.set(func() { d.why = fmt.Sprintf("Three wrong tries. Trying again in %d seconds", lk.secs) })
			case errors.Is(err, errOld):
				wait = 10 * time.Second
				d.set(func() { d.why = "Has the older version. Open Next Room " + version + " on that PC" })
			default:
				d.set(func() { d.why, wait = d.missing(fails) })
				if fails >= 2 && id != "" && d.moved(id) {
					continue
				}
			}
			select {
			case <-d.wake:
			case <-time.After(wait):
			}
			continue
		}
		d.mu.Lock()
		late := d.off || d.closed || d.asleep
		d.mu.Unlock()
		if late { // it was called off in the meantime
			l.c.Close()
			continue
		}
		fails = 0
		news := false
		d.set(func() {
			d.l, d.live, d.why, d.shown, d.since, d.frames, d.bytes = l, true, "", false, time.Now(), 0, 0
			d.guest, d.share, d.clipSeq, d.offer = false, false, 0, nil
			d.awake()
			d.unwoken, d.again, d.screen = false, time.Time{}, screenState{}
			d.pad, d.shake, d.sounds, d.deaf = padState{}, nil, false, ""
			if i := hex.EncodeToString(l.id); d.ID != i || d.Name != l.name {
				d.ID, d.Name, news = i, l.name, true
			}
		})
		if news {
			d.changed()
		}
		q := newQueue(l)
		d.mu.Lock()
		d.q = q
		full, dark := d.full, d.dark
		d.mu.Unlock()
		q.put(cName, []byte(myName))
		q.put(cUpdate, []byte(version))
		q.put(cView, []byte{b2i(full)})
		if dark {
			q.put(cScreen, []byte{1})
		}
		stopped := d.listen(l, q)
		q.stop()
		l.c.Close()
		d.set(func() {
			d.live, d.l, d.why = false, nil, "Lost the connection. Trying again"
			if stopped {
				d.why = "Someone pressed Stop on that PC"
			}
			if d.off {
				d.why = notConnected
			}
		})
		if stopped {
			select {
			case <-d.wake:
			case <-time.After(20 * time.Second):
			}
		}
	}
}

// look keeps searches of the network apart, so ten missing PCs don't mean ten searches at once.
var look struct {
	sync.Mutex
	at   time.Time
	seen []found
}

func recent(age time.Duration) []found {
	look.Lock()
	defer look.Unlock()
	if time.Since(look.at) > age {
		look.seen, look.at = lookAround(addresses()), time.Now()
	}
	return look.seen
}

// moved finds the PC again by its number when the router has given it a new address.
func (d *device) moved(id string) bool {
	for _, f := range recent(20 * time.Second) {
		if f.id == id {
			d.mu.Lock()
			same := d.Addr == f.addr
			d.Addr = f.addr
			d.mu.Unlock()
			if !same {
				d.changed()
			}
			return !same
		}
	}
	return false
}

func (d *device) listen(l *link, q *queue) (stopped bool) {
	stop := make(chan struct{})
	defer close(stop)
	go func() { // measures the delay, and tells the other side we're still here
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			q.put(cPing, binary.BigEndian.AppendUint64(nil, uint64(time.Now().UnixNano())))
			select {
			case <-stop:
				return
			case <-t.C:
			}
		}
	}()
	count := time.Now()
	for {
		k, b, err := l.read(maxMessage, 5*time.Second)
		if err != nil {
			return false
		}
		var dirty image.Rectangle
		tell, news := false, false
		d.mu.Lock()
		switch {
		case k == mFrame:
			w, h := d.pic.w, d.pic.h
			id, r, err := d.pic.apply(b)
			if err != nil {
				d.mu.Unlock()
				return false
			}
			dirty, tell = r, true
			if !d.shown || w != d.pic.w || h != d.pic.h {
				d.shown, d.why, dirty = true, "", image.Rectangle{}
			}
			d.frames++
			d.bytes += len(b)
			q.put(cAck, binary.BigEndian.AppendUint32(nil, id))
		case k == mState && len(b) > 0:
			d.locked, tell = b[0] == 1, true
		case k == mPointer && len(b) == 6:
			d.shape, d.guest, d.px, d.py, tell = b[0], b[1] == 1, get16(b, 1), get16(b, 2), true
			dirty = image.Rect(0, 0, 1, 1) // a small touch: the window works out the rest
		case k == mSpeed && len(b) == 8:
			d.copy, d.pack, d.behind, d.quality = get16(b, 0), get16(b, 1), get16(b, 2), get16(b, 3)
		case k == mScreen:
			if s, ok := readScreen(b); ok {
				d.screen, tell = s, true
				if s.State == lit && s.Why != "" { // it can't, or someone there wanted it on
					d.dark = false
				}
				if s.Why != "" || s.State != lit || !d.dark {
					d.darkAt = time.Time{}
				}
			}
		case k == mPad:
			if s, ok := readPadState(b); ok {
				d.pad, tell = s, true
			}
		case k == mSounds:
			d.sounds, tell = true, true
		case k == mRumble && len(b) == 3:
			if len(d.shake) < 64 {
				d.shake = append(d.shake, [3]byte(b))
			}
		case k == mHow:
			d.how = cleanName(b)
		case k == mPong && len(b) == 8:
			d.delay = ms(time.Since(time.Unix(0, int64(binary.BigEndian.Uint64(b)))))
		case k == mNote:
			if s := cleanName(b); len(d.notes) < 12 && (len(d.notes) == 0 || d.notes[len(d.notes)-1] != s) {
				d.notes = append(d.notes, s)
			}
			if s := cleanName(b); !d.shown && s != "" { // it's why there's no picture yet
				d.why, tell = s, true
			}
		case k == mWaker:
			if n, ok := readWaker(b); ok {
				if n.Why != "" { // it couldn't sleep
					d.awake()
				}
				why := n.Why
				n.Why = ""
				news = !d.waker.same(n) || why != ""
				d.waker, tell = n, true
			}
		case k == mShare && len(b) == 1:
			d.share, d.clipSeq, tell = b[0] == 1, 0, true
		case k == mStop:
			stopped = true
		}
		if e := time.Since(count).Seconds(); e >= 1 {
			d.fps, d.mbit = float64(d.frames)/e, float64(d.bytes)*8/1e6/e
			d.frames, d.bytes, count, tell = 0, 0, time.Now(), true
			if k != mFrame {
				dirty = image.Rect(0, 0, 1, 1)
			}
		}
		d.mu.Unlock()
		if tell {
			d.redraw(d, dirty)
		}
		if news {
			d.changed()
		}
		if k == mShare || k == mClip || k == mOffer || k == mWaker {
			d.got(k, b)
		}
		if stopped {
			return true
		}
	}
}

// queue sends input without ever making the window wait. A newer mouse position replaces
// one that hasn't gone yet.
type queue struct {
	mu   sync.Mutex
	list []message2
	bell chan struct{}
	dead bool
}
type message2 struct {
	kind byte
	data []byte
}

func newQueue(l *link) *queue {
	q := &queue{bell: make(chan struct{}, 1)}
	go func() {
		for range q.bell {
			for {
				q.mu.Lock()
				list, dead := q.list, q.dead
				q.list = nil
				q.mu.Unlock()
				if dead {
					return
				}
				if len(list) == 0 {
					break
				}
				for _, m := range list {
					if l.send(m.kind, m.data) != nil {
						l.c.Close()
						return
					}
				}
			}
		}
	}()
	return q
}

func (q *queue) put(kind byte, data []byte) {
	q.mu.Lock()
	n := len(q.list)
	switch {
	case q.dead:
	case kind == cMove && n > 0 && q.list[n-1].kind == cMove:
		q.list[n-1].data = data
	case n < 2000:
		q.list = append(q.list, message2{kind, data})
	}
	q.mu.Unlock()
	select {
	case q.bell <- struct{}{}:
	default:
	}
}

func (q *queue) stop() {
	q.mu.Lock()
	q.dead = true
	q.mu.Unlock()
	select {
	case q.bell <- struct{}{}:
	default:
	}
}

func (d *device) send(kind byte, b []byte) {
	d.mu.Lock()
	q := d.q
	live := d.live
	d.mu.Unlock()
	if q != nil && live {
		q.put(kind, b)
	}
}

// view asks for the full picture, or the small one a mini window needs.
func (d *device) view(full bool) {
	d.mu.Lock()
	same := d.full == full
	d.full = full
	if !same {
		d.views++
	}
	d.mu.Unlock()
	if !same {
		d.send(cView, []byte{b2i(full)})
	}
}

// sideOrder keeps the original button IDs and saved order within each group.
// Skip the main device before locking since its caller may already hold its lock.
func sideOrder(pcs []*device, main *device) ([]int, []bool) {
	live := make([]bool, len(pcs))
	order := make([]int, 0, len(pcs))
	for i, d := range pcs {
		if d == main {
			continue
		}
		d.mu.Lock()
		live[i] = d.live
		d.mu.Unlock()
		if live[i] {
			order = append(order, i)
		}
	}
	for i, d := range pcs {
		if d != main && !live[i] {
			order = append(order, i)
		}
	}
	return order, live
}

const notConnected = "Not connected"

// leave disconnects until the person presses it again. That's also how every PC starts out
// when Next Room opens. Files on their way have a connection of their own and carry on.
func (d *device) leave() {
	d.set(func() {
		if !d.asleep && d.stuck == "" {
			d.off, d.why = true, notConnected
		}
		d.dark, d.lost, d.waking = false, false, time.Time{}
	})
	d.hangUp()
}

// join connects to a PC that was left alone.
func (d *device) join() {
	d.set(func() { d.off, d.why = false, "Connecting" })
	d.poke()
}

func (d *device) hangUp() {
	d.mu.Lock()
	l := d.l
	d.mu.Unlock()
	if l != nil {
		l.c.Close()
	}
	d.poke()
}

func (d *device) speed() string {
	return fmt.Sprintf("%.0f pictures a second, %d ms behind", d.fps, d.copy+d.pack+d.behind)
}

func (d *device) report(now time.Time) string {
	how := d.how
	if how == "" {
		how = "the ordinary way"
	}
	s := fmt.Sprintf("Next Room %s, %s\r\nScreen %d x %d, %.0f pictures a second, %.1f Mbit/s, picture quality %d\r\nCopying the screen %d ms, packing %d ms, sending and drawing %d ms, network round trip %.1f ms\r\nPutting it on this window %.1f ms. The other PC copies its screen with: %s\r\n",
		version, now.Format("2-Jan-2006 3:04 PM"), d.pic.w, d.pic.h, d.fps, d.mbit, d.quality, d.copy, d.pack, d.behind, d.delay, d.drawMS, how)
	if d.pool != nil {
		s += "Sound: " + d.pool.String() + "\r\n"
	}
	for _, n := range d.notes {
		s += "Windows said: " + n + "\r\n"
	}
	return s
}

func b2i(b bool) byte {
	if b {
		return 1
	}
	return 0
}
