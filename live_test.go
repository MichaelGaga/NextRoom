package main

import (
	"os"
	"testing"
	"time"
)

// Drives a real running copy: NRT_PW=... go test -run Live
func TestLive(t *testing.T) {
	pw := os.Getenv("NRT_PW")
	if pw == "" {
		t.Skip("no running copy")
	}
	open := func() *device {
		d := newDevice("127.0.0.1", pw)
		go d.run()
		return d
	}
	until := func(d *device, what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 100; i++ {
			d.mu.Lock()
			y := ok()
			d.mu.Unlock()
			if y {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("never happened: %s (%s)", what, d.why)
	}
	a, mini := open(), open()
	a.full = true
	until(a, "a picture", func() bool { return a.live && a.pic.w > 480 })
	until(mini, "a mini", func() bool { return mini.live && mini.pic.w > 0 && mini.pic.w <= 480 })
	at := func(x, y int) []byte { return u16(x*65536/a.pic.w+32768/a.pic.w, y*65536/a.pic.h+32768/a.pic.h) }
	click := func(x, y int) {
		a.send(cMove, at(x, y))
		a.send(cButton, []byte{0, 1})
		a.send(cButton, []byte{0, 0})
		time.Sleep(300 * time.Millisecond)
	}
	mini.send(cKey, append(u16('X', 0x2D), 0, 0)) // a mini window can't type
	click(300, 260)
	for _, k := range [][2]int{{'H', 0x23}, {'E', 0x12}, {'L', 0x26}, {'L', 0x26}, {'O', 0x18}} {
		a.send(cKey, append(u16(k[0], k[1]), 0, 0))
		a.send(cKey, append(u16(k[0], k[1]), 0, 1))
	}
	time.Sleep(1200 * time.Millisecond)
	if os.Getenv("NRT_STOP") != "" {
		click(864, 18)
		until(a, "Stop", func() bool { return a.why == "Someone pressed Stop on that PC" })
		until(mini, "Stop there too", func() bool { return mini.why == "Someone pressed Stop on that PC" })
	} else {
		time.Sleep(3 * time.Second)
	}
	a.mu.Lock()
	t.Log(a.report(time.Now()), a.Name)
	a.mu.Unlock()
}
