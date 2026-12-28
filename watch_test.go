package main

import (
	"sync"
	"testing"
	"time"
)

// lively is a pretend screen that says when it changes, like the graphics card does.
type lively struct {
	pretend
	mu    sync.Mutex
	bell  chan struct{}
	at    time.Time // when it last changed
	shots int
}

func (l *lively) wait(most time.Duration) (time.Duration, bool) {
	select {
	case <-l.bell:
	case <-time.After(most):
	}
	return 0, true
}
func (l *lively) how() string { return "graphics card" }
func (l *lively) shoot() ([]byte, int, int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.shots++
	return append([]byte(nil), l.px...), l.w, l.h, nil
}

// A change on a quiet screen should arrive right away, without looking all the time.
func TestWatching(t *testing.T) {
	src := &lively{pretend: *newPretend("still"), bell: make(chan struct{}, 1)}
	for i := range src.px { // a plain page, so what arrives is exact at once
		src.px[i] = 250
	}
	p := startPC(t, "127.0.0.1", "abcd", "x", 1, func() source { return src })
	d, _, _ := connect(t, p.addr, "abcd")
	time.Sleep(1500 * time.Millisecond)
	src.mu.Lock()
	before := src.shots
	src.mu.Unlock()
	var total, worst time.Duration
	const times = 12
	for i := 0; i < times; i++ {
		time.Sleep(time.Duration(90+i*7) * time.Millisecond)
		src.mu.Lock()
		o := (400*src.w + 300 + i) * 4
		src.px[o] ^= 0xFF
		want := src.px[o]
		src.mu.Unlock()
		start := time.Now()
		select {
		case src.bell <- struct{}{}:
		default: // it's looking anyway
		}
		for {
			d.mu.Lock()
			got := d.pic.px[o]
			d.mu.Unlock()
			if got == want {
				break
			}
			if time.Since(start) > time.Second {
				t.Fatal("never came")
			}
			time.Sleep(200 * time.Microsecond)
		}
		took := time.Since(start)
		total += took
		worst = max(worst, took)
	}
	src.mu.Lock()
	n := src.shots - before
	src.mu.Unlock()
	t.Logf("a change shows after %v on average, %v at worst; looked %d times", total/times, worst, n)
	if worst > 90*time.Millisecond {
		t.Error("too slow")
	}
	time.Sleep(1200 * time.Millisecond)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.how != "graphics card" {
		t.Error("how:", d.how)
	}
}
