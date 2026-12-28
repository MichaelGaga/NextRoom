package main

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"time"
)

// source is a screen that can be copied. The real one is Windows; tests use a pretend one.
type source interface {
	follow() (state string, err error)
	shoot() (px []byte, w, h int, err error)
	pointer() (shape byte, x, y int) // x,y 0..65535
	close()
}

// watcher is a source that can tell when the screen changes, so there's no need to keep looking.
type watcher interface {
	// spent is how long fetching the new picture took. ok is false if it can't tell just now.
	wait(most time.Duration) (spent time.Duration, ok bool)
	how() string
}

const (
	miniWide  = 480
	miniEvery = 250 * time.Millisecond
	onTheWay  = 2 // frames on the way before waiting for the other side
)

// visit is one connected PC.
type visit struct {
	*link
	from   string
	named  atomic.Value
	full   atomic.Bool
	wake   chan struct{}
	done   chan struct{}
	once   sync.Once
	failed atomic.Bool
	shares bool // it knows it can share; only shareLoop touches this

	mu           sync.Mutex
	sent         map[uint32]time.Time
	newest       uint32
	behind       float64 // ms from sending a frame to it being drawn
	putX, putY   int     // where this visitor last put the pointer
	putAt        time.Time
	hurry        time.Time // a visitor who's doing something gets the fastest picture
	copyMS, pack float64
}

func newVisit(l *link, from string) *visit {
	v := &visit{link: l, from: from, wake: make(chan struct{}, 1), done: make(chan struct{}), sent: map[uint32]time.Time{}, behind: 20}
	v.named.Store(from)
	return v
}

func (v *visit) end() { v.once.Do(func() { close(v.done); v.c.Close() }) }
func (v *visit) nudge() {
	select {
	case v.wake <- struct{}{}:
	default:
	}
}
func (v *visit) busy() {
	v.mu.Lock()
	v.hurry = time.Now().Add(400 * time.Millisecond)
	v.mu.Unlock()
	v.nudge()
}
func (v *visit) ack(id uint32) {
	v.mu.Lock()
	if t, ok := v.sent[id]; ok {
		v.behind = v.behind*0.8 + float64(time.Since(t).Microseconds())/1000*0.2
	}
	for k := range v.sent {
		if int32(k-id) <= 0 {
			delete(v.sent, k)
		}
	}
	v.mu.Unlock()
	v.nudge()
}

// common deals with the messages that need nothing from Windows. It says if it took one.
func (v *visit) common(k byte, b []byte) bool {
	switch {
	case k == cAck && len(b) == 4:
		v.ack(binary.BigEndian.Uint32(b))
	case k == cPing:
		v.send(mPong, b)
	case k == cView && len(b) == 1:
		v.full.Store(b[0] == 1)
		v.nudge()
	case k == cName:
		if n := cleanName(b); n != "" {
			v.named.Store(n)
		}
	default:
		return false
	}
	return true
}

func ms(d time.Duration) float64 { return float64(d.Microseconds()) / 1000 }

// film sends the screen until the visitor leaves. Each round it sends only what changed
// since the last frame, and skips ahead when the line is busy, so it never falls behind.
func film(v *visit, src source, note func(string)) {
	defer src.close()
	var m maker
	var small []byte
	var id uint32
	var said, trouble, how string
	watch, _ := src.(watcher)
	const gap = 12 * time.Millisecond // between two pictures
	var lastPtr [6]byte
	quiet, lastSend, lastSpeed, lastShot := time.Now(), time.Now(), time.Now(), time.Time{}
	wasFull := false
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		full := v.full.Load()
		if full != wasFull {
			wasFull = full
			m.reset()
			quiet, lastShot = time.Now(), time.Time{}
		}
		v.mu.Lock()
		waiting, hurry, behind := len(v.sent), v.hurry, v.behind
		v.mu.Unlock()
		now := time.Now()
		every := 16 * time.Millisecond
		switch {
		case !full:
			every = miniEvery
		case now.Before(hurry):
		case now.Sub(quiet) > 5*time.Second:
			every = 100 * time.Millisecond
		case now.Sub(quiet) > 600*time.Millisecond:
			every = 50 * time.Millisecond
		}
		pause := every - now.Sub(lastShot)
		if waiting >= onTheWay {
			pause = 100 * time.Millisecond
		}
		seen, spent := false, time.Duration(0)
		if pause > 0 && full && waiting < onTheWay && watch != nil {
			// Anything that changes ends the wait at once, so it can be a longer one.
			time.Sleep(gap - now.Sub(lastShot))
			spent, seen = watch.wait(max(pause, 50*time.Millisecond) - max(gap-now.Sub(lastShot), 0))
		}
		if pause > 0 && !seen {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(pause)
			select {
			case <-v.done:
				return
			case <-v.wake:
				if waiting >= onTheWay || full != v.full.Load() {
					continue
				}
				if time.Since(lastShot) < gap || !full {
					time.Sleep(min(max(gap-time.Since(lastShot), 0), gap))
					if !full {
						continue
					}
				}
			case <-timer.C:
			}
		}
		select {
		case <-v.done:
			return
		default:
		}
		if time.Since(lastSend) > time.Second {
			if v.send(mBeat) != nil {
				v.end()
				return
			}
			lastSend = time.Now()
		}
		if waiting >= onTheWay {
			v.mu.Lock()
			waiting = len(v.sent)
			v.mu.Unlock()
			if waiting >= onTheWay {
				continue
			}
		}
		round := min(max(time.Since(lastShot), gap), every)
		lastShot = time.Now().Add(-spent)
		state, err := src.follow()
		if err == nil && state != said {
			said = state
			v.send(mState, []byte(state))
		}
		var px []byte
		var w, h int
		if err == nil {
			px, w, h, err = src.shoot()
		}
		if err != nil {
			if err.Error() != trouble {
				trouble = err.Error()
				v.send(mNote, []byte(trouble))
				note(trouble)
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		trouble = ""
		if full {
			shape, x, y := src.pointer()
			v.mu.Lock()
			mine := time.Since(v.putAt) < 300*time.Millisecond || near(x, v.putX) && near(y, v.putY)
			v.mu.Unlock()
			p := [6]byte{shape, 1}
			if mine {
				p[1] = 0
			} else {
				copy(p[2:], u16(x, y))
			}
			if p != lastPtr {
				lastPtr = p
				v.send(mPointer, p[:])
			}
		}
		if !full {
			if k := (w + miniWide - 1) / miniWide; k > 1 {
				small, w, h = shrink(px, w, h, k, small)
				px = small
			}
		}
		copied := time.Now()
		sharpen := int(250*time.Millisecond/round) + 1
		ps := m.make(px, w, h, sharpen)
		if len(ps) > 0 {
			b := frame(id, w, h, ps)
			v.mu.Lock()
			v.copyMS = v.copyMS*0.9 + ms(copied.Sub(lastShot))*0.1
			v.pack = v.pack*0.9 + ms(time.Since(copied))*0.1
			v.sent[id] = time.Now()
			v.mu.Unlock()
			if v.send(mFrame, b) != nil {
				v.end()
				return
			}
			id++
			lastSend = time.Now()
			quiet = lastSend
			if behind > 70 && m.quality > 35 {
				m.quality -= 4
			} else if behind < 45 && m.quality < 80 {
				m.quality++
			}
		}
		if full && time.Since(lastSpeed) > time.Second {
			lastSpeed = time.Now()
			v.mu.Lock()
			b := u16(int(v.copyMS), int(v.pack), int(v.behind), m.quality)
			v.mu.Unlock()
			v.send(mSpeed, b)
			if watch != nil && watch.how() != how {
				how = watch.how()
				v.send(mHow, []byte(how))
			}
		}
	}
}

func near(a, b int) bool { d := a - b; return d < 100 && d > -100 }
