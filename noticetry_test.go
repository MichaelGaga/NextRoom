//go:build darwin

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Clicks the way Next Room on Windows sends them.
func TestDemoNoticeMac(t *testing.T) {
	f := os.Getenv("NRT_HOST")
	if f == "" {
		t.Skip()
	}
	pw, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	W, _ := strconv.Atoi(os.Getenv("NRT_W"))
	H, _ := strconv.Atoi(os.Getenv("NRT_H"))
	d := newDevice("127.0.0.1", string(pw))
	go d.run()
	defer func() { d.set(func() { d.closed = true }); d.hangUp() }()
	d.view(true)
	time.Sleep(3 * time.Second)
	to := func(x, y int) { d.send(cMove, u16((x*65536+32768)/W, (y*65536+32768)/H)) }
	shot := func(n string) { exec.Command("/usr/sbin/screencapture", "-x", "shots/"+n+".png").Run() }
	to(100, 300)
	shot("70-bar")
	time.Sleep(4 * time.Second)
	shot("71-line")
	to(W/2, 1)
	time.Sleep(900 * time.Millisecond)
	shot("72-back")
	x := W/2 - 80
	to(x, 12)
	time.Sleep(100 * time.Millisecond)
	d.send(cButton, []byte{0, 1})
	for i := 0; i <= 40; i++ {
		to(x+i*6, 12+i*H/45)
		time.Sleep(15 * time.Millisecond)
	}
	d.send(cButton, []byte{0, 0})
	time.Sleep(300 * time.Millisecond)
	shot("73-dragged")
	to(100, 300)
	time.Sleep(1500 * time.Millisecond)
	shot("74-line")
	to(x+80+240, H-2)
	time.Sleep(900 * time.Millisecond)
	shot("75-again")
	d.mu.Lock()
	t.Log("before Stop:", d.live, d.why)
	d.mu.Unlock()
	click := func(x, y int) {
		to(x, y)
		time.Sleep(100 * time.Millisecond)
		d.send(cButton, []byte{0, 1})
		time.Sleep(60 * time.Millisecond)
		d.send(cButton, []byte{0, 0})
	}
	_ = strings.TrimSpace
	k, _ := strconv.Atoi(os.Getenv("NRT_STOP"))
	click(x+80+240+k, H-14)
	time.Sleep(1500 * time.Millisecond)
	d.mu.Lock()
	t.Log("after Stop:", d.live, d.why)
	d.mu.Unlock()
}
