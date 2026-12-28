package main

import (
	"encoding/json"
	"sync"
	"time"
)

// A PC's own screen can be off while it's being controlled.

// screenState is what the other side is told about it.
type screenState struct {
	State string // lit, off (the monitor itself is off), black (on, but showing nothing)
	Why   string `json:",omitempty"`
}

const (
	lit   = "lit"
	off   = "off"
	black = "black"

	darkGrace = 20 * time.Second // a lost connection may come straight back
)

func readScreen(b []byte) (s screenState, ok bool) {
	if len(b) > 1024 || json.Unmarshal(b, &s) != nil || s.State != lit && s.State != off && s.State != black {
		return screenState{}, false
	}
	s.Why = cleanName([]byte(s.Why))
	return s, true
}

func (s screenState) bytes() []byte { b, _ := json.Marshal(s); return b }

// darkRoom keeps the screen off for as long as someone who's connected wants it off, so it
// can never be left off with nobody able to put it back on.
type darkRoom struct {
	mu    sync.Mutex
	want  map[*visit]bool
	until time.Time // it stays off till then, in case whoever left comes back
	why   string    // why it's coming back on, when that's news
	state screenState
	poke  chan struct{}
	act   func(dark bool) screenState // does it, and says how it turned out
	tell  func(screenState)
	grace time.Duration
}

func newDarkRoom(act func(bool) screenState, tell func(screenState)) *darkRoom {
	return &darkRoom{want: map[*visit]bool{}, state: screenState{State: lit}, poke: make(chan struct{}, 1), act: act, tell: tell, grace: darkGrace}
}

func (r *darkRoom) nudge() {
	select {
	case r.poke <- struct{}{}:
	default:
	}
}

func (r *darkRoom) now() screenState { r.mu.Lock(); defer r.mu.Unlock(); return r.state }

// ask is a visitor turning it off or on. There's one screen, so on means on for everyone.
func (r *darkRoom) ask(v *visit, dark bool) {
	r.mu.Lock()
	if dark {
		r.want[v] = true
	} else {
		r.clear("")
	}
	r.mu.Unlock()
	r.nudge()
}

func (r *darkRoom) clear(why string) { clear(r.want); r.until, r.why = time.Time{}, why }

func (r *darkRoom) left(v *visit) {
	r.mu.Lock()
	if r.want[v] {
		delete(r.want, v)
		r.until = time.Now().Add(r.grace)
	}
	r.mu.Unlock()
}

// touched is someone there using the keyboard or the mouse buttons.
func (r *darkRoom) touched() {
	r.mu.Lock()
	if len(r.want) > 0 || time.Now().Before(r.until) {
		r.clear("Someone used that PC, so its screen came back on")
	}
	r.mu.Unlock()
	r.nudge()
}

// wanted says how it should be now.
func (r *darkRoom) wanted() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.want) > 0 || time.Now().Before(r.until)
}

func (r *darkRoom) step() {
	want := r.wanted()
	if want == (r.now().State != lit) {
		return
	}
	s := r.act(want)
	r.mu.Lock()
	if want && s.State == lit { // it can't be done here
		r.clear("")
	} else if !want && s.Why == "" {
		s.Why = r.why
	}
	r.state, r.why = s, ""
	r.mu.Unlock()
	r.tell(s)
}

func (r *darkRoom) run() {
	for {
		select {
		case <-r.poke:
		case <-time.After(time.Second):
		}
		r.step()
	}
}

// monitor is one screen that can be told to switch itself off over its cable.
type monitor interface {
	power() (int, error) // 1 on, 4 off
	set(int) error
	free()
}

const (
	monitorOn  = 1
	monitorOff = 4
)

// switchMonitors turns every monitor off or on. It says how many there are and how many did
// it, and if turning one off made Windows lose it, in which case it's asked to come back.
func switchMonitors(list func() []monitor, count func() int, dark bool, settle time.Duration) (all, did int, lost bool) {
	before := count()
	ms := list()
	defer func() {
		for _, m := range ms {
			m.free()
		}
	}()
	to := monitorOn
	if dark {
		to = monitorOff
	}
	var asked []monitor
	for _, m := range ms {
		if _, err := m.power(); err != nil && dark {
			continue // it doesn't take orders, a laptop's own screen for one
		}
		if m.set(to) == nil {
			asked = append(asked, m)
		}
	}
	if len(asked) == 0 {
		return max(before, len(ms)), 0, false
	}
	time.Sleep(settle)
	if dark && count() < before {
		for _, m := range asked {
			m.set(monitorOn)
		}
		return before, 0, true
	}
	for _, m := range asked {
		p, err := m.power()
		if dark && (err != nil || p != monitorOn) || !dark && err == nil && p == monitorOn {
			did++
		} else if !dark {
			m.set(monitorOn) // some need asking twice
		}
	}
	return max(before, len(ms)), did, false
}

// screenLine is what to say beside the button. The caller holds d.mu.
func (d *device) screenLine() string {
	s := d.screen
	switch {
	case !d.live:
		return ""
	case time.Since(d.darkAt) < 12*time.Second && d.dark:
		return "Turning its screen off"
	case time.Since(d.darkAt) < 12*time.Second:
		return "Turning its screen on"
	case s.Why != "":
		return s.Why
	case s.State == off:
		return "Its own screen is off. You can keep using it from here."
	case s.State == black:
		return "Its own screen is black. You can keep using it from here."
	}
	return ""
}

// flipScreen turns its own screen off or back on. It says no if that PC is too old for it.
func (d *device) flipScreen() bool {
	d.mu.Lock()
	if d.screen.State == "" {
		d.mu.Unlock()
		return false
	}
	d.dark, d.darkAt, d.screen.Why = d.screen.State == lit, time.Now(), ""
	b := []byte{b2i(d.dark)}
	d.mu.Unlock()
	d.send(cScreen, b)
	return true
}

// restart also covers shutting down for good.
func (d *device) restart(again bool) {
	d.mu.Lock()
	d.dark = false
	k := byte(cPower)
	if again {
		k, d.again = cRestart, time.Now()
	}
	d.mu.Unlock()
	d.send(k, nil)
}
