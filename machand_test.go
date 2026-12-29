//go:build darwin

package main

import (
	"os"
	"testing"
	"time"
)

// TestDemoHand says whether the app running on this Mac lets another computer move the pointer.
func TestDemoHand(t *testing.T) {
	f := os.Getenv("NRT_HOST")
	if f == "" {
		t.Skip()
	}
	pw, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	d := newDevice("127.0.0.1", string(pw))
	go d.run()
	defer func() { d.set(func() { d.closed = true }); d.hangUp() }()
	d.view(true)
	time.Sleep(3 * time.Second)
	me := &macScreen{}
	for _, to := range [][2]int{{12000, 20000}, {40000, 45000}, {25000, 30000}} {
		d.send(cMove, u16(to[0], to[1]))
		time.Sleep(700 * time.Millisecond)
		_, x, y := me.pointer()
		t.Log("asked for", to, "pointer at", x, y, "moved:", abs(x-to[0]) < 300 && abs(y-to[1]) < 300)
	}
	d.mu.Lock()
	t.Log("picture", d.pic.w, d.pic.h, "| it says:", d.screen.Why, "|", d.why, d.stuck, d.notes)
	d.mu.Unlock()
}
