// Putting a PC to sleep and waking it again. A sleeping PC's network card still listens
// for one thing: a "magic packet" that spells out the card's own number.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

const wakeFor = 2 * time.Minute // how long to keep trying before saying it didn't work

// waker is what a controlled PC says about being woken.
type waker struct {
	Macs  []string // its network cards, the one in use first
	Wired bool     // on a cable
	Card  string   // what Windows says about the card: "yes", "no", or nothing if it won't say
	Sleep bool     // it has the kind of sleep it can be woken from
	Why   string   `json:",omitempty"` // it was asked to sleep and couldn't
}

func readWaker(b []byte) (w waker, ok bool) {
	if len(b) > 4096 || json.Unmarshal(b, &w) != nil || len(w.Macs) > 8 {
		return waker{}, false
	}
	good := w.Macs[:0]
	for _, m := range w.Macs {
		if h, err := net.ParseMAC(m); err == nil && len(h) == 6 {
			good = append(good, h.String())
		}
	}
	w.Macs, w.Why = good, cleanName([]byte(w.Why))
	return w, true
}

func (w waker) same(o waker) bool {
	a, _ := json.Marshal(w)
	b, _ := json.Marshal(o)
	return bytes.Equal(a, b)
}

func magic(mac string) []byte {
	h, err := net.ParseMAC(mac)
	if err != nil || len(h) != 6 {
		return nil
	}
	return append(bytes.Repeat([]byte{0xFF}, 6), bytes.Repeat(h, 16)...)
}

type route struct{ from, to string }

// routes is every home network this PC is on, and the address that reaches all of it.
func routes() (out []route) {
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.To4() == nil || !n.IP.IsPrivate() || len(n.Mask) != 4 {
				continue
			}
			ip := n.IP.To4()
			all := net.IPv4(ip[0]|^n.Mask[0], ip[1]|^n.Mask[1], ip[2]|^n.Mask[2], ip[3]|^n.Mask[3])
			out = append(out, route{ip.String(), all.String()}, route{ip.String(), "255.255.255.255"})
		}
	}
	return append(out, route{"", "255.255.255.255"})
}

var wakePorts = []int{9, 7}

// sendWake calls every card by its number, on every network this PC is on.
func sendWake(macs []string, to []route) (sent int) {
	for _, r := range to {
		for _, m := range macs {
			for _, p := range wakePorts {
				if err := shout(r.from, r.to, p, magic(m)); err == nil {
					sent++
				}
			}
		}
	}
	return
}

// resting is the addresses of PCs put to sleep on purpose. Even looking for them could
// wake some of them up, so they're left alone until someone presses Wake.
var resting sync.Map

// rest is called once a PC has been asked to sleep.
func (d *device) rest() {
	d.mu.Lock()
	d.asleep, d.waking = true, time.Time{}
	resting.Store(d.Addr, true)
	d.mu.Unlock()
	d.send(cSleep, nil)
	d.changed()
	d.touch()
}

func (d *device) wakeUp() {
	d.mu.Lock()
	d.asleep, d.off, d.unwoken, d.waking, d.why = false, false, false, time.Now(), "Waking it up"
	resting.Delete(d.Addr)
	macs := d.waker.Macs
	d.mu.Unlock()
	go sendWake(macs, routes())
	d.changed()
	d.poke()
	d.set(func() {})
}

// awake is called when it answered. The caller holds d.mu.
func (d *device) awake() {
	d.asleep, d.lost, d.waking = false, false, time.Time{}
	resting.Delete(d.Addr)
}

// missing says what to tell the person about a PC that doesn't answer, and how long to
// wait before trying again. The caller holds d.mu.
func (d *device) missing(fails int) (why string, wait time.Duration) {
	wait = min(time.Duration(fails)*time.Second, 10*time.Second)
	if !d.waking.IsZero() {
		if time.Since(d.waking) < wakeFor {
			go sendWake(d.waker.Macs, routes())
			return "Waking it up", 2 * time.Second
		}
		d.waking, d.unwoken = time.Time{}, true
	}
	d.lost = fails >= 2 || d.unwoken
	switch {
	case time.Since(d.again) < 3*time.Minute:
		return "Restarting", 2 * time.Second
	case d.unwoken:
		return "It didn't wake up. Press its power button this time", wait
	case fails == 1:
		return "Connecting", wait
	case len(d.waker.Macs) > 0:
		return "Can't find it. It may be asleep or off", wait
	}
	return "Can't find it. Still looking", wait
}

// canWake is true when Wake is the button to show. The caller holds d.mu.
func (d *device) canWake() bool {
	return !d.live && len(d.waker.Macs) > 0 && (d.asleep || d.lost || !d.waking.IsZero())
}

// sleepAsk is the question before putting it to sleep, or why it can't be. The caller holds d.mu.
func (d *device) sleepAsk() (text string, can bool) {
	w, n := d.waker, d.label()
	switch {
	case !d.live:
		return n + " isn't connected right now.", false
	case len(w.Macs) == 0:
		return fmt.Sprintf("%s needs Next Room %s for this. Open it there first.", n, version), false
	case !w.Sleep:
		return n + " has a kind of sleep that the Wake button can't end, so it stays awake.", false
	case w.Wired && w.Card != "no":
		return "Put " + n + " to sleep?\n\nPress Wake to bring it back.", true
	case !w.Wired:
		return "Put " + n + " to sleep?\n\nIt's on Wi-Fi, where Wake often doesn't work. If it doesn't, someone has to press its power button.", true
	}
	return "Put " + n + " to sleep?\n\nIts network card says it can't be woken. Someone may have to press its power button.", true
}

// readCards makes sense of what Windows said while getting ready: number, on or off, and
// 0 if it may wake this PC.
func readCards(out string) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(l), "|")
		if len(f) != 3 {
			continue
		}
		h, err := net.ParseMAC(f[0])
		if err != nil {
			continue
		}
		switch {
		case f[1] == "Enabled" && f[2] == "0":
			m[h.String()] = "yes"
		case f[1] == "Unsupported" || f[1] == "Disabled":
			m[h.String()] = "no"
		}
	}
	return m
}
