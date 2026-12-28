package main

import (
	"errors"
	"image"
	"sync"
	"testing"
	"time"
)

func TestDarkRoom(t *testing.T) {
	var mu sync.Mutex
	var did []bool
	var told []screenState
	can := true
	r := newDarkRoom(func(d bool) screenState {
		mu.Lock()
		defer mu.Unlock()
		did = append(did, d)
		if d && can {
			return screenState{State: off}
		}
		if d {
			return screenState{State: lit, Why: "no"}
		}
		return screenState{State: lit}
	}, func(s screenState) { mu.Lock(); told = append(told, s); mu.Unlock() })
	r.grace = 60 * time.Millisecond
	a, b := &visit{}, &visit{}
	is := func(what, state, why string, n int) {
		t.Helper()
		r.step()
		mu.Lock()
		defer mu.Unlock()
		if s := r.now(); s.State != state || s.Why != why || len(did) != n || len(told) != n {
			t.Fatal(what, s, did, told)
		}
	}
	is("start", lit, "", 0)
	r.ask(a, true)
	is("off", off, "", 1)
	is("still off", off, "", 1)
	r.left(a)
	is("just left", off, "", 1)
	r.ask(b, true) // the same PC, back again
	time.Sleep(80 * time.Millisecond)
	is("came back", off, "", 1)
	r.left(a) // the old connection ends late
	r.left(b)
	time.Sleep(80 * time.Millisecond)
	is("gone for good", lit, "", 2)
	r.left(b)
	is("left with it on", lit, "", 2)
	r.touched()
	is("touched with it on", lit, "", 2)
	r.ask(a, true)
	r.ask(b, true)
	is("both", off, "", 3)
	r.ask(b, false)
	is("one turns it on", lit, "", 4)
	r.ask(a, true)
	is("off again", off, "", 5)
	r.touched()
	is("touched", lit, "Someone used that PC, so its screen came back on", 6)
	r.ask(a, true)
	is("news is told once", off, "", 7)
	r.ask(a, false)
	is("on", lit, "", 8)
	can = false
	r.ask(a, true)
	is("can't", lit, "no", 9)
	is("doesn't keep trying", lit, "no", 9)
}

type pretendMonitor struct {
	p      int
	deaf   bool // takes no orders
	wakes  bool // turns itself straight back on
	twice  bool // needs asking twice
	freed  int
	orders []int
}

func (m *pretendMonitor) power() (int, error) {
	if m.deaf {
		return 0, errors.New("deaf")
	}
	return m.p, nil
}
func (m *pretendMonitor) set(p int) error {
	if m.deaf {
		return errors.New("deaf")
	}
	m.orders = append(m.orders, p)
	if m.twice && p == monitorOn {
		m.twice = false
		return nil
	}
	if m.p = p; m.wakes {
		m.p = monitorOn
	}
	return nil
}
func (m *pretendMonitor) free() { m.freed++ }

func TestMonitors(t *testing.T) {
	good, laptop, wakes, twice := &pretendMonitor{p: 1}, &pretendMonitor{deaf: true}, &pretendMonitor{p: 1, wakes: true}, &pretendMonitor{p: 1, twice: true}
	on := func(ms ...*pretendMonitor) func() []monitor {
		return func() (l []monitor) {
			for _, m := range ms {
				l = append(l, m)
			}
			return
		}
	}
	n := func(k int) func() int { return func() int { return k } }
	check := func(what string, all, did int, lost bool, a, b int, c bool) {
		t.Helper()
		if all != a || did != b || lost != c {
			t.Error(what, all, did, lost)
		}
	}
	all, did, lost := switchMonitors(on(good), n(1), true, 0)
	check("off", all, did, lost, 1, 1, false)
	all, did, lost = switchMonitors(on(good), n(1), false, 0)
	check("on", all, did, lost, 1, 1, false)
	all, did, lost = switchMonitors(on(good, laptop), n(2), true, 0)
	check("one of two", all, did, lost, 2, 1, false)
	all, did, lost = switchMonitors(on(laptop), n(1), true, 0)
	check("laptop", all, did, lost, 1, 0, false)
	all, did, lost = switchMonitors(on(), n(1), true, 0)
	check("none listed", all, did, lost, 1, 0, false)
	all, did, lost = switchMonitors(on(wakes), n(1), true, 0)
	check("wakes itself", all, did, lost, 1, 0, false)
	switchMonitors(on(twice), n(1), true, 0)
	if switchMonitors(on(twice), n(1), false, 0); twice.p != monitorOn {
		t.Error("should ask again")
	}
	left := 2 // Windows loses it once it's off
	good.p, good.orders = 1, nil
	all, did, lost = switchMonitors(on(good), func() int { left--; return left }, true, 0)
	check("lost", all, did, lost, 1, 0, true)
	if good.p != monitorOn || good.freed == 0 {
		t.Error("a lost one should be asked back", good.orders)
	}
}

func TestScreenMessages(t *testing.T) {
	for _, s := range []screenState{{State: lit}, {State: off}, {State: black, Why: "x"}} {
		if g, ok := readScreen(s.bytes()); !ok || g != s {
			t.Error(s, g, ok)
		}
	}
	for _, b := range []string{"", "{}", `{"State":"x"}`, "null"} {
		if _, ok := readScreen([]byte(b)); ok {
			t.Error(b)
		}
	}
}

// The whole way: the button here, a pretend PC there, and a lost connection in between.
func TestScreenOff(t *testing.T) {
	r := newDarkRoom(func(d bool) screenState {
		if d {
			return screenState{State: off}
		}
		return screenState{State: lit}
	}, nil)
	p := startPC(t, "127.0.0.19", "abcd", "x", 1, func() source { return newPretend("still") })
	r.tell = func(s screenState) {
		p.mu.Lock()
		v := p.v
		p.mu.Unlock()
		v.send(mScreen, s.bytes())
	}
	go r.run()
	asked := make(chan byte, 9)
	p.saw = func(v *visit, k byte, b []byte) {
		if k == cView {
			v.send(mScreen, r.now().bytes())
		}
		if k == cScreen {
			r.ask(v, b[0] == 1)
			asked <- b[0]
		}
	}
	d := newDevice("127.0.0.19", "abcd")
	d.redraw = func(*device, image.Rectangle) {}
	d.changed = func() {}
	go d.run()
	defer func() { d.mu.Lock(); d.closed = true; d.mu.Unlock(); d.hangUp() }()
	until := func(what string, f func() bool) {
		t.Helper()
		for end := time.Now().Add(6 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			d.mu.Lock()
			ok := f()
			d.mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(end) {
				t.Fatal(what, d.screen, d.dark)
			}
		}
	}
	if d.flipScreen() {
		t.Error("nothing to flip yet")
	}
	until("it's lit", func() bool { return d.live && d.screen.State == lit })
	d.flipScreen()
	until("off", func() bool { return d.screen.State == off && d.screenLine() != "" })
	p.mu.Lock()
	v := p.v
	p.mu.Unlock()
	v.end() // the line drops
	r.left(v)
	until("lost", func() bool { return !d.live })
	until("off again by itself", func() bool { return d.live && d.screen.State == off })
	if a, b := <-asked, <-asked; a != 1 || b != 1 {
		t.Error("asked", a, b)
	}
	r.touched()
	until("someone used it", func() bool { return d.screen.State == lit && d.screen.Why != "" && !d.dark })
}
