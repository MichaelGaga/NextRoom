package main

import (
	"encoding/json"
	"os"
	"time"
)

// notice is the orange bar on the computer being controlled. It says who's there, then
// shrinks to a thin line at the edge of the screen. Resting the mouse on the line brings the
// bar back with its Stop button, and dragging the bar moves it along the edge or to the
// other one.
type notice struct {
	Middle int  // along the screen, in thousandths
	Low    bool // at the bottom
	Side   int  // Windows: -1 left, 1 right, 0 top or bottom
	Along  int  // vertical center in thousandths for side docking
	file   string
	text   string
	out    bool // the whole bar, not the line
	at     time.Time
}

func loadNotice(file string) notice {
	n := notice{Middle: 500}
	if b, err := os.ReadFile(file); err == nil {
		json.Unmarshal(b, &n)
	}
	n.Middle, n.file = min(max(n.Middle, 0), 1000), file
	return n
}

func (n *notice) save() {
	b, _ := json.Marshal(n)
	os.WriteFile(n.file, b, 0o600)
}

// say gives it something else to say, which shows for a moment. Nothing takes it away.
func (n *notice) say(text string) (changed bool) {
	if text == n.text {
		return false
	}
	n.text, n.out, n.at = text, true, time.Now().Add(4*time.Second)
	return true
}

// step says whether the whole bar should show. over is the mouse on it, busy a button held.
func (n *notice) step(over, busy bool, now time.Time) (changed bool) {
	was := n.out
	n.out = barStep(n.out, over, over, busy, true, &n.at, now)
	return n.out != was
}

// place is where it goes on a screen, from the top left.
func (n *notice) place(W, H, w, h int) (x, y int) {
	if n.Side != 0 {
		if n.Side > 0 {
			x = max(W-w, 0)
		}
		y = min(max(H*min(max(n.Along, 0), 1000)/1000-h/2, 0), max(H-h, 0))
		return x, y
	}
	x = min(max(W*n.Middle/1000-w/2, 0), max(W-w, 0))
	if n.Low {
		y = H - h
	}
	return x, y
}

// drag puts its left edge at x, on whichever edge of the screen the mouse is nearer to.
func (n *notice) drag(W, H, w, x, mouseY int) {
	n.Side = 0
	x = min(max(x, 0), max(W-w, 0))
	n.Middle, n.Low = (x+w/2)*1000/max(W, 1), mouseY > H/2
}
