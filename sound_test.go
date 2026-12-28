package main

import (
	"encoding/binary"
	"errors"
	"math"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func tone(from, n int) []byte {
	b := make([]byte, 0, 4*n)
	for i := from; i < from+n; i++ {
		v := uint16(int16(12000 * math.Sin(float64(i)*2*math.Pi*440/soundRate)))
		b = binary.LittleEndian.AppendUint16(binary.LittleEndian.AppendUint16(b, v), v)
	}
	return b
}

// roughest is the biggest step between two samples: a click stands out from a smooth tone.
func roughest(s []int16, last int16) (int, int16) {
	worst := 0
	for i := 0; i < len(s); i += 2 {
		worst = max(worst, abs(int(s[i])-int(last)))
		last = s[i]
	}
	return worst, last
}

// Five minutes with clocks that don't agree and packets that come late, without waiting for it.
func TestPoolKeepsUp(t *testing.T) {
	for _, off := range []float64{-300e-6, 0, 300e-6} { // three times worse than real sound cards
		for _, late := range []float64{0, 8, 45} { // ms
			t.Run("", func(t *testing.T) {
				t.Parallel()
				p := newPool()
				r := rand.New(rand.NewSource(1))
				out := make([]int16, 2*480)
				var last int16
				sent, rough, silent := 0, 0, 0
				arrives := 0.0
				for ms := 0.0; ms < 300e3; ms += 10 {
					for {
						due := float64(sent) / (soundRate / 1000) * (1 + off)
						if due+10 > ms {
							break
						}
						if arrives < due {
							arrives = due + r.Float64()*late
						}
						if arrives > ms {
							break
						}
						p.put(tone(sent, 480))
						sent += 480
					}
					p.take(out)
					if ms > 60e3 { // it has had time to learn how late things come
						var w int
						w, last = roughest(out, last)
						rough = max(rough, w)
						if out[0] == 0 && out[100] == 0 && out[501] == 0 {
							silent++
						}
					} else {
						last = out[len(out)-2]
					}
				}
				t.Logf("clocks %+.0f ppm apart, up to %.0f ms late: %v, %d ms left, biggest step %d", off*1e6, late, p, len(p.q)/2/soundMS, rough)
				if silent > 3 || p.skips > 0 || rough > 900 && p.dry > 12 || p.dry > 12 {
					t.Error("it doesn't keep up", silent, rough)
				}
				if have := len(p.q) / 2; have > p.want+60*soundMS {
					t.Error("it falls behind", have/soundMS)
				}
			})
		}
	}
}

func TestPoolStopsAndStarts(t *testing.T) {
	p := newPool()
	out := make([]int16, 2*480)
	var last int16
	rough, heard := 0, 0
	for turn := 0; turn < 50; turn++ { // short sounds with quiet between, like someone clicking about
		for i := 0; i < 20; i++ {
			if i < 6 {
				p.put(tone(turn*37+i*480, 480))
			} else if i == 9 {
				p.put(nil)
			}
			p.take(out)
			var w int
			w, last = roughest(out, last)
			rough = max(rough, w)
			for _, x := range out {
				if x != 0 {
					heard++
				}
			}
		}
	}
	t.Log(p, "biggest step", rough, "heard", heard/2/480)
	if p.dry != 0 || p.want != soundLow {
		t.Error("quiet isn't trouble", p)
	}
	if rough > 900 {
		t.Error("it clicks", rough)
	}
	if heard < 50*6*480*2*9/10 {
		t.Error("the ends are missing", heard)
	}
	p.put(make([]byte, 4*soundRate)) // a second at once, after the Wi-Fi was gone
	if len(p.q)/2 != p.want || p.skips != 1 {
		t.Error("it plays old sound", len(p.q)/2)
	}
}

// player is this PC's speakers for a test.
type player struct {
	mu    sync.Mutex
	heard []int16
	fails atomic.Bool
}

func (p *player) speak(fill func([]int16), stop <-chan struct{}) error {
	if p.fails.Load() {
		return errors.New("no speakers")
	}
	t := time.NewTicker(10 * time.Millisecond)
	defer t.Stop()
	out := make([]int16, 2*480)
	for {
		select {
		case <-stop:
			return nil
		case <-t.C:
			fill(out)
			p.mu.Lock()
			p.heard = append(p.heard, out...)
			p.mu.Unlock()
		}
	}
}

func (p *player) loud(d time.Duration) int {
	p.mu.Lock()
	p.heard = nil
	p.mu.Unlock()
	time.Sleep(d)
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, x := range p.heard {
		if x > 1000 || x < -1000 {
			n++
		}
	}
	return n * 100 / max(len(p.heard), 1)
}

func TestSound(t *testing.T) {
	var listening atomic.Int32
	var broken atomic.Bool
	src := func() source { return newPretend("video") }
	pc := startPC(t, "127.0.0.21", "abcd", "x", 1, src)
	pc.plays = func(give func([]byte), stop <-chan struct{}) error {
		if broken.Load() {
			return errNoSound
		}
		listening.Add(1)
		defer listening.Add(-1)
		give(nil)
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for n := 0; !broken.Load(); n += 480 {
			select {
			case <-stop:
				return nil
			case <-tick.C:
				give(tone(n, 480))
			}
		}
		return nil
	}
	d := newDevice("127.0.0.21", "abcd")
	d.full = true
	go d.run()
	defer d.set(func() { d.closed = true })
	var big atomic.Pointer[device]
	big.Store(d)
	var p player
	go (&ears{who: big.Load, speak: p.speak}).run()
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(8 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("never:", what)
			}
		}
	}
	until("listening", func() bool { return listening.Load() == 1 })
	time.Sleep(500 * time.Millisecond)
	if l := p.loud(time.Second); l < 80 {
		t.Error("it's hardly heard", l)
	}
	d.mu.Lock()
	t.Log(d.pool, "beside", int(d.fps), "pictures a second")
	d.mu.Unlock()
	if !d.flipSound() {
		t.Error("can't mute")
	}
	until("quiet when muted", func() bool { return listening.Load() == 0 })
	if l := p.loud(300 * time.Millisecond); l != 0 {
		t.Error("still heard", l)
	}
	d.flipSound()
	until("back", func() bool { return listening.Load() == 1 })
	big.Store(nil) // back to all PCs
	until("quiet when its picture closes", func() bool { return listening.Load() == 0 })
	big.Store(d)
	until("back again", func() bool { return listening.Load() == 1 })
	said := func() string { d.mu.Lock(); defer d.mu.Unlock(); return d.deaf }
	broken.Store(true)
	until("why there's none", func() bool { return said() == errNoSound.Error() })
	broken.Store(false)
	until("back once it has speakers", func() bool { return said() == "" && listening.Load() == 1 })
	d.flipSound()
	until("quiet", func() bool { return listening.Load() == 0 })
	p.fails.Store(true)
	d.flipSound()
	until("why this PC can't", func() bool { return said() != "" })
	p.fails.Store(false)
	until("back once this one has", func() bool { return said() == "" })
	d.hangUp()
	until("quiet when the connection goes", func() bool { return listening.Load() == 0 })
	until("and back with it", func() bool { return listening.Load() == 1 })
}

func TestSoundOlderPC(t *testing.T) {
	startPC(t, "127.0.0.22", "abcd", "x", 1, func() source { return newPretend("still") })
	d := newDevice("127.0.0.22", "abcd")
	d.full = true
	go d.run()
	defer d.set(func() { d.closed = true })
	time.Sleep(1200 * time.Millisecond)
	if d.audible() || d.flipSound() || d.Quiet {
		t.Error("that version can't send any")
	}
}
