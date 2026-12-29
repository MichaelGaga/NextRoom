package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// What reaches the other PC and what stays here, key by key. "+" is down and "-" is up.
func TestFullKeys(t *testing.T) {
	names := map[string]uint32{"win": 0x5B, "alt": 0xA4, "tab": 9, "e": 'E', "ctrl": 0xA2, "shift": 0xA0, "esc": 0x1B}
	for _, c := range []struct {
		what         string
		altTab, on   bool
		keys         string
		there, local string
	}{
		{"everything goes there", false, true, "+win +e -e -win +alt +tab -tab -alt +ctrl +shift +esc -esc -shift -ctrl",
			"+5b +45 -45 -5b +12 +9 -9 -12 +11 +10 +1b -1b -10 -11", ""},
		{"Alt+Tab stays", true, true, "+win -win +alt +tab -tab -alt +tab -tab", "+5b -5b +12 -12 +9 -9", "+alt +tab -tab -alt"},
		{"nobody there", false, false, "+win -win", "", "+win -win"},
		{"let go after it went away", false, true, "+alt off -alt +e -e", "+12 -12", "+e -e"},
		{"held since before", false, false, "+shift on -shift +e -e", "-10 +45 -45", "+shift -shift"},
	} {
		var there, local []string
		g := &grabber{inFront: func() bool { return true }}
		g.passItOn = func(vk, _, _ int, up bool) {
			there = append(there, fmt.Sprintf("%s%x", map[bool]string{true: "-", false: "+"}[up], vk))
		}
		g.on.Store(c.on)
		g.altTab.Store(c.altTab)
		for _, k := range strings.Fields(c.keys) {
			if k == "on" || k == "off" {
				g.on.Store(k == "on")
				continue
			}
			i := keyInfo{VK: names[k[1:]]}
			if k[0] == '-' {
				i.Flags = 0x80
			}
			if !g.key(i) {
				local = append(local, k)
			}
		}
		if a, b := strings.Join(there, " "), strings.Join(local, " "); a != c.there || b != c.local {
			t.Errorf("%s: there %q, here %q", c.what, a, b)
		}
	}
}

func TestFullBar(t *testing.T) {
	now := time.Now()
	at := now.Add(3 * time.Second)
	out := true
	step := func(after time.Duration, top, over, busy, live, want bool) {
		t.Helper()
		now = now.Add(after)
		if out = barStep(out, top, over, busy, live, &at, now); out != want {
			t.Fatal("bar out:", out)
		}
	}
	const ms = time.Millisecond
	step(2900*ms, false, false, false, true, true) // shown at first
	step(200*ms, false, false, false, true, false)
	step(100*ms, true, false, false, true, false) // only passing by
	step(100*ms, false, false, false, true, false)
	step(100*ms, true, false, false, true, false)
	step(300*ms, true, false, true, true, false) // dragging a window there
	step(100*ms, true, false, false, true, false)
	step(300*ms, true, false, false, true, true)
	step(5000*ms, false, true, false, true, true) // over the bar
	step(600*ms, false, false, false, true, true)
	step(200*ms, false, false, false, true, false)
	step(100*ms, false, false, false, false, true) // that PC went away
	step(5000*ms, false, false, false, false, true)
	step(800*ms, false, false, false, true, false)
}
