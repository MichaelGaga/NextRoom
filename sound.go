package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Sound goes over a connection of its own, so a big picture never holds it up. It's plain
// 16 bit stereo: a hundredth of what a home network carries, and nothing is lost.
const (
	soundRate = 48000 // frames a second, each a left and a right
	soundMS   = soundRate / 1000
	soundLow  = 30 * soundMS  // the least that waits here before playing
	soundHigh = 200 * soundMS // and the most, when the network is bumpy
	soundJump = 150 * soundMS // this much too late is skipped instead of played
)

var errNoSound = errors.New("No sound: that PC has no speakers set up.")

// pool holds the sound that has arrived and not been played yet. The two PCs' clocks never
// agree exactly, so it plays a touch faster or slower to keep the same amount waiting.
type pool struct {
	mu     sync.Mutex
	q      []int16 // left, right, left, right
	going  bool
	ended  bool // it went quiet there, so running out is no trouble
	out    bool // it ran out, and why isn't known yet
	want   int  // frames to keep waiting
	level  float64
	fade   int // frames of the start that still have to come up
	tail   int // frames after the end that still have to die away, so nothing clicks
	last   [2]int16
	calm   int // frames played since it last ran out
	dry    int // how often it ran out when it shouldn't
	skips  int
	played int
}

const fadeFrames = 2 * soundMS

func newPool() *pool { return &pool{want: soundLow} }

// put adds what arrived. Nothing at all means it's quiet there from now on.
func (p *pool) put(b []byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(b) < 4 {
		p.ended, p.out = true, false
		return
	}
	if p.out { // there was more, it only came too late
		p.want, p.calm = min(p.want+10*soundMS, soundHigh), 0
		p.dry++
	}
	p.ended, p.out = false, false
	for i := 0; i+3 < len(b); i += 4 {
		p.q = append(p.q, int16(binary.LittleEndian.Uint16(b[i:])), int16(binary.LittleEndian.Uint16(b[i+2:])))
	}
	if have := len(p.q) / 2; have > p.want+soundJump {
		p.drop(have - p.want)
		p.fade, p.level = fadeFrames, float64(p.want)
		p.skips++
	}
}

func (p *pool) drop(frames int) { p.q = p.q[:copy(p.q, p.q[2*frames:])] }

// take fills out with what should be heard next.
func (p *pool) take(out []int16) {
	p.mu.Lock()
	defer p.mu.Unlock()
	clear(out)
	n, have, m := len(out)/2, len(p.q)/2, 0
	defer func() {
		for i := m; p.tail > 0 && i < n; i++ {
			p.tail--
			out[2*i], out[2*i+1] = int16(int(p.last[0])*p.tail/fadeFrames), int16(int(p.last[1])*p.tail/fadeFrames)
		}
	}()
	if n == 0 {
		return
	}
	if !p.going {
		if have == 0 || have < max(p.want, n) && !p.ended {
			return
		}
		p.going, p.fade, p.level = true, fadeFrames, float64(have)
	}
	p.level += (float64(have) - p.level) * min(1, float64(n)/float64(soundRate/4))
	m = n
	switch slack := float64(8 * soundMS); {
	case p.level > float64(p.want)+slack:
		m = n + max(n/200, 1)
	case p.level < float64(p.want)-slack && !p.ended:
		m = n - max(n/200, 1)
	}
	if have < m {
		m = min(n, have)
		copy(out, p.q[:2*m])
		p.going, p.out, p.tail = false, !p.ended, fadeFrames
	} else {
		for i := 0; i < n; i++ {
			at := float64(i) * float64(m) / float64(n)
			a := int(at)
			b, part := min(a+1, have-1), at-float64(a)
			for c := 0; c < 2; c++ {
				x, y := float64(p.q[2*a+c]), float64(p.q[2*b+c])
				out[2*i+c] = int16(x + (y-x)*part)
			}
		}
		if p.calm += n; p.calm > 60*soundRate {
			p.want, p.calm = max(p.want-2*soundMS, soundLow), 0
		}
	}
	for i := 0; p.fade > 0 && i < n; i++ {
		up := fadeFrames - p.fade
		out[2*i], out[2*i+1] = int16(int(out[2*i])*up/fadeFrames), int16(int(out[2*i+1])*up/fadeFrames)
		p.fade--
	}
	if m > 0 {
		end := 2 * min(m, n)
		p.last = [2]int16{out[end-2], out[end-1]}
	}
	p.drop(m)
	p.played += m
}

func (p *pool) String() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return fmt.Sprintf("%d ms waiting, ran out %d times, skipped %d times, %d s played", p.want/soundMS, p.dry, p.skips, p.played/soundRate)
}

// speaker plays what fill gives it until stop closes or something changes, like headphones
// being unplugged. nil means it only has to be opened again.
type speaker func(fill func([]int16), stop <-chan struct{}) error

// microphone is the other end: it gives what that PC is playing.
type microphone func(give func([]byte), stop <-chan struct{}) error

func hush(l *link) { // little on its way, so what's late is late by little
	if c, ok := l.c.NetConn().(*net.TCPConn); ok {
		c.SetWriteBuffer(32 << 10)
		c.SetReadBuffer(64 << 10)
	}
}

// sendSound is the controlled PC's end. It goes on until the other side leaves or allowed says no.
func sendSound(l *link, listen microphone, allowed func() bool, note func(string)) {
	defer l.c.Close()
	hush(l)
	stop := make(chan struct{})
	var once sync.Once
	end := func() { once.Do(func() { close(stop); l.c.Close() }) }
	defer end()
	go func() {
		defer end()
		for {
			if _, _, err := l.read(64, 6*time.Second); err != nil {
				return
			}
		}
	}()
	go func() {
		defer end()
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if !allowed() || l.send(mBeat) != nil {
					return
				}
			}
		}
	}()
	quiet, said := soundRate, "" // how long it's been quiet, in frames
	for {
		err := listen(func(b []byte) {
			if said != "" {
				said = ""
				l.send(mNote)
			}
			loud := false
			for _, x := range b {
				if x != 0 {
					loud = true
					break
				}
			}
			if loud {
				quiet = 0
			} else {
				was := quiet
				quiet += max(len(b)/4, soundRate/100)
				if was >= soundRate/5 {
					return
				}
				if quiet >= soundRate/5 {
					b = nil
				} else if len(b) == 0 {
					return
				}
			}
			if l.send(mSound, b) != nil {
				end()
			}
		}, stop)
		wait := 50 * time.Millisecond
		if err != nil {
			wait = 2 * time.Second
			if s := err.Error(); s != said {
				said = s
				note(s)
				l.send(mNote, []byte(s))
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
	}
}

// ears plays the sound of the PC in the big picture.
type ears struct {
	who   func() *device
	speak speaker
}

func (e *ears) run() {
	for {
		if d := e.who(); d != nil && d.audible() {
			if e.hear(d) != nil {
				time.Sleep(time.Second)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (d *device) audible() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.live && d.full && d.sounds && !d.Quiet
}

func (d *device) mute(s string) {
	d.mu.Lock()
	news := d.deaf != s
	d.deaf = s
	d.mu.Unlock()
	if news {
		d.touch()
	}
}

func (e *ears) hear(d *device) error {
	d.mu.Lock()
	addr, pw, since := d.Addr, d.Password, d.since
	d.mu.Unlock()
	l, err := dial(addr, pw)
	if err != nil {
		return err
	}
	hush(l)
	p := newPool()
	d.mu.Lock()
	d.pool = p
	d.mu.Unlock()
	stop := make(chan struct{})
	var once sync.Once
	end := func() { once.Do(func() { close(stop); l.c.Close() }) }
	var all sync.WaitGroup
	defer func() { end(); all.Wait(); d.mute("") }()
	if err := l.send(cSound); err != nil {
		return err
	}
	all.Go(func() {
		defer end()
		for n := 0; ; n++ {
			d.mu.Lock()
			same := d.since == since
			d.mu.Unlock()
			if !same || e.who() != d || !d.audible() {
				return
			}
			if n%20 == 0 && l.send(cPing) != nil {
				return
			}
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	})
	var here, there string // what's wrong on each side
	var say sync.Mutex
	tell := func(which *string, s string) {
		say.Lock()
		defer say.Unlock()
		*which = s
		if here != "" {
			d.mute(here)
		} else {
			d.mute(there)
		}
	}
	all.Go(func() {
		for {
			err := e.speak(func(out []int16) {
				if here != "" { // only this one writes it
					tell(&here, "")
				}
				p.take(out)
			}, stop)
			wait := 50 * time.Millisecond
			if err != nil {
				tell(&here, "No sound: this PC has nothing to play it on.")
				wait = 2 * time.Second
			}
			select {
			case <-stop:
				return
			case <-time.After(wait):
			}
		}
	})
	for {
		k, b, err := l.read(1<<20, 5*time.Second)
		if err != nil {
			select {
			case <-stop:
				return nil
			default:
				return err
			}
		}
		switch k {
		case mSound:
			p.put(b)
		case mNote:
			tell(&there, cleanName(b))
		}
	}
}

// flipSound switches that PC's sound on or off here. false means it can't send any.
func (d *device) flipSound() bool {
	d.mu.Lock()
	ok := d.live && d.sounds
	if ok {
		d.Quiet = !d.Quiet
	}
	d.mu.Unlock()
	if ok {
		d.changed()
	}
	return ok
}
