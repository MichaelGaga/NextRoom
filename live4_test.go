package main

import (
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// Hears a real running copy whose PC is playing a 440 tone: NRT_PW5=...
func TestLiveSound(t *testing.T) {
	pw := os.Getenv("NRT_PW5")
	if pw == "" {
		t.Skip("no running copy")
	}
	d := newDevice("127.0.0.1", pw)
	d.full = true
	go d.run()
	defer d.set(func() { d.closed = true })
	var big atomic.Pointer[device]
	big.Store(d)
	var p player
	go (&ears{who: big.Load, speak: p.speak}).run()
	time.Sleep(4 * time.Second)
	loud := p.loud(5 * time.Second)
	p.mu.Lock()
	last := p.heard[0]
	ups, worst := 0, 0
	for i := 0; i < len(p.heard); i += 2 {
		if last < 0 && p.heard[i] >= 0 {
			ups++
		}
		worst = max(worst, abs(int(p.heard[i])-int(last)))
		last = p.heard[i]
	}
	secs := float64(len(p.heard)) / 2 / soundRate
	p.mu.Unlock()
	d.mu.Lock()
	defer d.mu.Unlock()
	t.Logf("loud %d%%, %.1f Hz, biggest step %d, %v, says %q", loud, float64(ups)/secs, worst, d.pool, d.deaf)
	if hz := float64(ups) / secs; hz < 435 || hz > 445 || loud < 70 {
		t.Error("that isn't the tone")
	}
}
