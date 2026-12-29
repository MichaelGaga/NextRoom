package main

import (
	"testing"
	"time"
)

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
