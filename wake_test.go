package main

import (
	"bytes"
	"encoding/json"
	"net"
	"strings"
	"testing"
	"time"
)

func TestMagic(t *testing.T) {
	b := magic("a1:b2:c3:d4:e5:f6")
	if len(b) != 102 || !bytes.Equal(b[:6], []byte{255, 255, 255, 255, 255, 255}) {
		t.Fatal(len(b))
	}
	for i := 6; i < 102; i += 6 {
		if !bytes.Equal(b[i:i+6], []byte{0xa1, 0xb2, 0xc3, 0xd4, 0xe5, 0xf6}) {
			t.Fatal(i)
		}
	}
	if magic("nope") != nil || magic("01:02:03:04:05:06:07:08") != nil {
		t.Fatal("took a bad number")
	}
}

func TestReadCards(t *testing.T) {
	m := readCards("A1-B2-C3-D4-E5-F6|Enabled|0\r\n00-00-00-00-00-02|Enabled|1\r\n00-00-00-00-00-03|Unsupported|1\r\nrubbish\r\n00-00-00-00-00-04||0\r\n")
	if len(m) != 2 || m["a1:b2:c3:d4:e5:f6"] != "yes" || m["00:00:00:00:00:03"] != "no" {
		t.Fatal(m)
	}
	w, ok := readWaker([]byte(`{"Macs":["a1-b2-c3-d4-e5-f6","../x",""],"Wired":true,"Why":"a\u0000b"}`))
	if !ok || len(w.Macs) != 1 || w.Macs[0] != "a1:b2:c3:d4:e5:f6" || w.Why != "ab" {
		t.Fatal(ok, w)
	}
}

func TestSleepAsk(t *testing.T) {
	d := newDevice("x", "")
	d.Name, d.live = "Study PC", true
	mac := []string{"a1:b2:c3:d4:e5:f6"}
	for _, c := range []struct {
		w    waker
		can  bool
		says string
	}{
		{waker{}, false, "needs Next Room"},
		{waker{Macs: mac, Wired: true}, false, "can't end"},
		{waker{Macs: mac, Wired: true, Card: "yes", Sleep: true}, true, "bring it back"},
		{waker{Macs: mac, Wired: true, Card: "no", Sleep: true}, true, "can't be woken"},
		{waker{Macs: mac, Sleep: true}, true, "Wi-Fi"},
	} {
		d.waker = c.w
		if s, can := d.sleepAsk(); can != c.can || !strings.Contains(s, c.says) {
			t.Error(c.w, can, s)
		}
	}
}

// Asleep: nobody calls it. Wake: the packet goes out, and it's connected again.
func TestSleepAndWake(t *testing.T) {
	p := startPC(t, "10.77.0.41", "pass", "Study PC", 9, func() source {
		return &pretend{w: 64, h: 64, px: make([]byte, 64*64*4), state: "\x00Default"}
	})
	p.waker = &waker{Macs: []string{"a1:b2:c3:d4:e5:f6"}, Wired: true, Sleep: true}
	wakePorts = []int{47999}
	defer func() { wakePorts = []int{9, 7} }()
	ear, err := net.ListenPacket("udp4", ":47999")
	if err != nil {
		t.Fatal(err)
	}
	defer ear.Close()
	heard := make(chan int, 1)
	go func() {
		b := make([]byte, 2000)
		for n := 0; ; n++ {
			k, _, err := ear.ReadFrom(b)
			if err != nil {
				return
			}
			if bytes.Equal(b[:k], magic("a1:b2:c3:d4:e5:f6")) {
				select {
				case heard <- 1:
				default:
				}
				go func() { time.Sleep(3 * time.Second); p.napping.Store(false) }() // starting up
			}
		}
	}()
	d := newDevice("10.77.0.41", "pass")
	saved := 0
	d.changed = func() { saved++ }
	go d.run()
	wait := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 400; i++ {
			d.mu.Lock()
			y := ok()
			d.mu.Unlock()
			if y {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("never:", what, d.why)
	}
	wait("live", func() bool { return d.live && len(d.waker.Macs) == 1 })
	d.rest()
	wait("asleep", func() bool { return !d.live && d.why == "Asleep" && d.canWake() })
	calls := p.calls.Load()
	time.Sleep(3 * time.Second)
	if p.calls.Load() != calls {
		t.Fatal("a sleeping PC was called, which could wake it")
	}
	if len(lookAround([]string{"10.77.0.2"})) != 0 || p.calls.Load() != calls {
		t.Fatal("looking around called it")
	}
	d.wakeUp()
	select {
	case <-heard:
	case <-time.After(2 * time.Second):
		t.Fatal("no magic packet on the network")
	}
	wait("waking", func() bool { return d.why == "Waking it up" })
	wait("back", func() bool { return d.live && d.waking.IsZero() && !d.asleep })
	if saved < 3 {
		t.Error("not saved", saved)
	}
	// It couldn't sleep: it says why and stays connected.
	b, _ := json.Marshal(waker{Macs: []string{"a1:b2:c3:d4:e5:f6"}, Why: "no"})
	why := make(chan string, 1)
	d.got = func(k byte, b []byte) { w, _ := readWaker(b); why <- w.Why }
	d.mu.Lock()
	d.asleep = true
	d.mu.Unlock()
	p.v.send(mWaker, b)
	if <-why != "no" {
		t.Fatal()
	}
	wait("awake after all", func() bool { return d.live && !d.asleep && d.waker.Why == "" })
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	d.hangUp()
}

func TestNeverWakes(t *testing.T) {
	d := newDevice("x", "")
	d.waker.Macs = []string{"a1:b2:c3:d4:e5:f6"}
	d.waking = time.Now().Add(-wakeFor)
	if why, _ := d.missing(9); !strings.Contains(why, "didn't wake") || !d.canWake() {
		t.Fatal(why)
	}
	if why, _ := d.missing(10); !strings.Contains(why, "didn't wake") {
		t.Fatal(why)
	}
}
