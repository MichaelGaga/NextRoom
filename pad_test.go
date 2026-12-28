package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"
)

type fakeBus struct {
	mu                     sync.Mutex
	opened, closed, plugs  int
	out                    int
	got                    []padReport
	shake                  func(large, small byte)
	noOpen, noPlug, noSend bool
	slow                   time.Duration
}

func (f *fakeBus) open() (padBus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noOpen {
		return nil, errors.New("no bus")
	}
	f.opened++
	return f, nil
}
func (f *fakeBus) close() { f.mu.Lock(); f.closed++; f.mu.Unlock() }
func (f *fakeBus) plug(r func(large, small byte)) (madePad, error) {
	time.Sleep(f.slow)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.noPlug {
		return nil, errors.New("no room")
	}
	f.plugs++
	f.out++
	f.shake = r
	return &fakePad{f}, nil
}

type fakePad struct{ f *fakeBus }

func (p *fakePad) send(r padReport) error {
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	if p.f.noSend {
		return errors.New("gone")
	}
	p.f.got = append(p.f.got, r)
	return nil
}
func (p *fakePad) unplug() { p.f.mu.Lock(); p.f.out--; p.f.mu.Unlock() }

func (f *fakeBus) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		f.mu.Lock()
		y := ok()
		f.mu.Unlock()
		if y {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("%s: opened %d closed %d plugs %d out %d got %v", what, f.opened, f.closed, f.plugs, f.out, f.got)
		}
	}
}

func TestPadRack(t *testing.T) {
	f := &fakeBus{slow: 30 * time.Millisecond}
	var shook []byte
	var mu sync.Mutex
	troubles := 0
	p := newPadRack(f.open, func(s int, l, r byte) { mu.Lock(); shook = append(shook, byte(s), l, r); mu.Unlock() }, func(error) { mu.Lock(); troubles++; mu.Unlock() })
	p.set(1, false, padReport{}) // nothing to do yet
	time.Sleep(20 * time.Millisecond)
	f.until(t, "left alone", func() bool { return f.opened == 0 })
	p.set(1, true, padReport{1})
	p.set(1, true, padReport{2}) // while it's still being plugged in
	f.until(t, "plugged in", func() bool { return f.out == 1 && len(f.got) > 0 && f.got[len(f.got)-1] == padReport{2} })
	f.shake(9, 8)
	mu.Lock()
	if string(shook) != string([]byte{1, 9, 8}) {
		t.Error(shook)
	}
	mu.Unlock()
	for i := byte(3); i < 50; i++ {
		p.set(1, true, padReport{i})
		time.Sleep(time.Millisecond)
	}
	f.until(t, "keeps up", func() bool { return f.got[len(f.got)-1] == padReport{49} && f.plugs == 1 && len(f.got) > 20 })
	p.set(3, true, padReport{7})
	f.until(t, "a second one", func() bool { return f.out == 2 })
	p.set(1, false, padReport{})
	f.until(t, "one out", func() bool { return f.out == 1 && f.closed == 0 })
	p.clear()
	f.until(t, "all out", func() bool { return f.out == 0 && f.closed == 1 })
	p.set(0, true, padReport{5})
	f.until(t, "back again", func() bool { return f.out == 1 && f.opened == 2 })
	f.mu.Lock()
	f.noSend = true
	f.mu.Unlock()
	p.set(0, true, padReport{6})
	f.until(t, "let go after trouble", func() bool { return f.out == 0 })
	f.mu.Lock()
	f.noSend = false
	f.mu.Unlock()
	f.until(t, "and tried again", func() bool { return f.out == 1 && f.got[len(f.got)-1] == padReport{6} })
	p.close()
	f.until(t, "closed", func() bool { return f.out == 0 && f.opened == f.closed })
	n := f.plugs
	p.set(0, true, padReport{1})
	time.Sleep(60 * time.Millisecond)
	f.until(t, "stays closed", func() bool { return f.plugs == n && f.out == 0 })
	mu.Lock()
	defer mu.Unlock()
	if troubles != 1 {
		t.Error("troubles", troubles)
	}
}

type fakeReader struct {
	mu    sync.Mutex
	pads  [maxPads]*padReport
	reads [maxPads]int
	shook []byte
}

func (f *fakeReader) read(i int) (padReport, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads[i]++
	if f.pads[i] == nil {
		return padReport{}, false
	}
	return *f.pads[i], true
}
func (f *fakeReader) rumble(i int, l, s byte) {
	f.mu.Lock()
	f.shook = append(f.shook, byte(i), l, s)
	f.mu.Unlock()
}

// The whole way: a controller here, a pretend PC there, and a pretend driver on it.
func TestPads(t *testing.T) {
	f := &fakeBus{}
	p := startPC(t, "127.0.0.21", "abcd", "x", 1, func() source { return newPretend("still") })
	state := padState{State: padMissing}
	var rack *padRack
	p.saw = func(v *visit, k byte, b []byte) {
		switch k {
		case cView:
			if b[0] == 1 {
				rack = newPadRack(f.open, func(s int, l, r byte) { v.send(mRumble, []byte{byte(s), l, r}) }, func(error) {})
				v.send(mPad, state.bytes())
			} else if rack != nil {
				rack.clear()
			}
		case cPadSet:
			state.State = padReady
			v.send(mPad, state.bytes())
		case cPad:
			if s, on, r, ok := readPad(b); ok {
				rack.set(s, on, r)
			} else {
				t.Error("damaged", b)
			}
		}
	}
	d := newDevice("127.0.0.21", "abcd")
	d.full = true
	go d.run()
	defer func() { d.mu.Lock(); d.closed = true; d.mu.Unlock(); d.hangUp() }()
	in := &fakeReader{}
	var mu sync.Mutex
	big, front, count := d, true, -1
	desk := &padDesk{from: in, who: func() (*device, bool) { mu.Lock(); defer mu.Unlock(); return big, front }, news: func(n int) { mu.Lock(); count = n; mu.Unlock() }}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(desk.step(time.Now())):
			}
		}
	}()
	set := func(i int, r *padReport) { in.mu.Lock(); in.pads[i] = r; in.mu.Unlock() }
	is := func(b *device, f bool) { mu.Lock(); big, front = b, f; mu.Unlock() }
	last := func(r padReport) func() bool {
		return func() bool { return f.out == 1 && len(f.got) > 0 && f.got[len(f.got)-1] == r }
	}
	set(0, &padReport{1})
	f.until(t, "noticed", func() bool { mu.Lock(); defer mu.Unlock(); return count == 1 })
	f.until(t, "waits for the driver", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.pad.State == padMissing && f.plugs == 0 })
	d.send(cPadSet, nil)
	f.until(t, "works once it's there", last(padReport{1}))
	set(0, &padReport{2})
	f.until(t, "follows", last(padReport{2}))
	f.shake(200, 100)
	f.until(t, "rumbles", func() bool {
		in.mu.Lock()
		defer in.mu.Unlock()
		return string(in.shook) == string([]byte{0, 200, 100})
	})
	is(d, false) // another window here
	f.until(t, "lets go of the buttons, but stays in", last(padReport{}))
	f.until(t, "stops shaking", func() bool {
		in.mu.Lock()
		defer in.mu.Unlock()
		return string(in.shook) == string([]byte{0, 200, 100, 0, 0, 0})
	})
	set(0, &padReport{3})
	time.Sleep(250 * time.Millisecond)
	f.until(t, "not for that PC", last(padReport{}))
	is(d, true)
	f.until(t, "back in front", last(padReport{3}))
	p.mu.Lock()
	v := p.v
	p.mu.Unlock()
	old := rack
	v.end()
	old.close()
	f.until(t, "plugged in again after a lost connection", func() bool { return f.plugs == 2 && f.out == 1 })
	d.view(false) // back to the list
	is(nil, true)
	f.until(t, "out", func() bool { return f.out == 0 })
	d.view(true)
	is(d, true)
	f.until(t, "in", last(padReport{3}))
	set(0, nil)
	f.until(t, "unplugged here", func() bool { return f.out == 0 })
	in.mu.Lock()
	if in.reads[2] > 9 {
		t.Error("looks for missing ones too often", in.reads)
	}
	in.mu.Unlock()
}

func TestPadMessages(t *testing.T) {
	r := padReport{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	if s, on, g, ok := readPad(padMessage(2, true, r)); !ok || s != 2 || !on || g != r {
		t.Error(s, on, g, ok)
	}
	for _, b := range [][]byte{nil, make([]byte, 13), make([]byte, 15), append([]byte{4, 1}, r[:]...), append([]byte{0, 2}, r[:]...)} {
		if _, _, _, ok := readPad(b); ok {
			t.Error(b)
		}
	}
	for _, b := range []string{"", "{}", `{"State":"x"}`} {
		if _, ok := readPadState([]byte(b)); ok {
			t.Error(b)
		}
	}
}

func TestSumOfDownload(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/there" {
			w.WriteHeader(404)
		}
		w.Write([]byte("the driver"))
	}))
	defer s.Close()
	sum := sha256.Sum256([]byte("the driver"))
	good := hex.EncodeToString(sum[:])
	to := t.TempDir() + "/f"
	if err := fetch("it", s.URL+"/there", good, to); err != nil {
		t.Error(err)
	}
	for _, c := range [][2]string{{"/there", good[:63] + "x"}, {"/gone", good}} {
		if err := fetch("it", s.URL+c[0], c[1], to+"2"); err == nil || there(to+"2") {
			t.Error("kept it", c)
		}
	}
	s.Close()
	if err := fetch("it", s.URL+"/there", good, to+"2"); err == nil {
		t.Error("nobody there")
	}
}

func there(f string) bool { _, err := os.Stat(f); return err == nil }
