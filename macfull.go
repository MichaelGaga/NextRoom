//go:build !windows

package main

import "time"

// ---- Full screen on the Mac.

func (a *macApp) setFull() {
	if a.full || a.big == nil {
		return
	}
	a.release()
	a.full, a.bar, a.barAt = true, true, time.Now().Add(3*time.Second) // long enough to read how to leave
	a.notch = a.sh.full(true)
	a.holdOn()
	a.last = ""
	a.draw()
}

// unfull gives the window its edges back.
func (a *macApp) unfull() {
	if !a.full {
		return
	}
	a.full = false
	a.release()
	a.sh.hold(false)
	a.sh.full(false)
}

// holdOn keeps the person in, unless Command+Tab is theirs or there's nothing to be in.
func (a *macApp) holdOn() {
	a.big.mu.Lock()
	live := a.big.live
	a.big.mu.Unlock()
	a.sh.hold(live && !a.opts.AltTab)
}

func (a *macApp) barPlace() (x, y, w, h int) {
	w = min(760, a.W)
	return (a.W - w) / 2, a.notch, w, 46
}

// watchFull is told ten times a second where the mouse is.
func (a *macApp) watchFull(x, y int, front, busy bool) {
	if !a.full || a.big == nil {
		return
	}
	a.holdOn()
	a.big.mu.Lock()
	live := a.big.live
	a.big.mu.Unlock()
	bx, by, bw, bh := a.barPlace()
	over := x >= bx-16 && x < bx+bw+16 && y < by+bh+16
	if out := barStep(a.bar, front && y <= 1, over, busy, live, &a.barAt, time.Now()); out != a.bar {
		a.bar = out
		a.draw()
	}
}

func (a *macApp) barRow(b *builder) {
	if !a.bar {
		return
	}
	d := a.big
	line := barSays
	if !d.live {
		if line = d.why; line == "" {
			line = "Connecting"
		}
	}
	t := "Command+Tab here: off"
	if a.opts.AltTab {
		t = "Command+Tab here: on"
	}
	x, y, w, h := a.barPlace()
	b.button(bFullName, d.label()+": "+line, x, y, w-360, h)
	b.button(bAltTab, t, x+w-360, y, 200, h)
	b.button(bUnfull, "Exit full screen", x+w-160, y, 160, h)
}
