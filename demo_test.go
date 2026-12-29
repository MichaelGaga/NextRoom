package main

import (
	"fmt"
	"image"
	_ "image/png"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type shown struct{ pretend }

func (p *shown) pointer() (byte, int, int) { return 2, 30000, 30000 }

// TestDemo keeps pretend PCs up so the real windows can be tried: NRT_DEMO=folder of pictures.
func TestDemo(t *testing.T) {
	dir := os.Getenv("NRT_DEMO")
	if dir == "" {
		t.Skip()
	}
	pcs := map[string]*pretendPC{}
	for i, n := range strings.Split("Study PC,Lounge laptop,Garage PC", ",") {
		f, err := os.Open(dir + "/" + n + ".png")
		if err != nil {
			t.Fatal(err)
		}
		im, _, err := image.Decode(f)
		if err != nil {
			t.Fatal(err)
		}
		b := im.Bounds()
		px := make([]byte, b.Dx()*b.Dy()*4)
		for y := 0; y < b.Dy(); y++ {
			for x := 0; x < b.Dx(); x++ {
				r, g, bl, _ := im.At(x, y).RGBA()
				o := (y*b.Dx() + x) * 4
				px[o], px[o+1], px[o+2], px[o+3] = byte(bl>>8), byte(g>>8), byte(r>>8), 255
			}
		}
		p := startPC(t, "10.77.0."+[]string{"20", "34", "41"}[i], "pass-"+[]string{"a", "b", "c"}[i], n, byte(i+1), func() source {
			s := &shown{pretend{w: b.Dx(), h: b.Dy(), px: px, state: "\x00Default", cost: 5 * time.Millisecond}}
			s.mode.Store("typing")
			if n == "Garage PC" {
				s.state = "\x01Winlogon"
			}
			return s
		})
		p.slow = 4 * time.Second
		shareDemo(p, dir, n)
		mac := fmt.Sprintf("02:00:00:00:00:%02x", 0x10+i)
		p.waker = &waker{Macs: []string{mac}, Wired: n != "Garage PC", Card: "yes", Sleep: n != "Lounge laptop"}
		pcs[mac] = p
		p.plays = func(give func([]byte), stop <-chan struct{}) error {
			if n == "Garage PC" {
				return errNoSound
			}
			t := time.NewTicker(10 * time.Millisecond)
			defer t.Stop()
			for at := 0; ; at += 480 {
				select {
				case <-stop:
					return nil
				case <-t.C:
					give(tone(at, 480))
				}
			}
		}
		if n == "Lounge laptop" {
			p.says = saidNo
		}
	}
	ear, err := net.ListenPacket("udp4", ":9")
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 2000)
	for start := time.Now(); time.Since(start) < 20*time.Minute; {
		ear.SetReadDeadline(time.Now().Add(time.Minute))
		if k, _, err := ear.ReadFrom(b); err == nil && k == 102 {
			if p := pcs[net.HardwareAddr(b[6:12]).String()]; p != nil && p.napping.Load() {
				time.AfterFunc(5*time.Second, func() { p.napping.Store(false) })
			}
		}
	}
}

// shareDemo makes a pretend PC take files and the clipboard, and writes down what it gets.
func shareDemo(p *pretendPC, dir, n string) {
	d := dir + "/desk/" + n
	os.MkdirAll(d, 0o755)
	var mu sync.Mutex
	note := func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		w, _ := os.OpenFile(dir+"/log.txt", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		fmt.Fprintf(w, n+": "+f+"\n", a...)
		w.Close()
	}
	var full *visit
	p.place = place{desktop: d, temp: dir + "/temp", copied: func(s []string) error { note("clipboard has %q", s); return nil },
		clip: func(uint32) ([]string, error) { return strings.Split(os.Getenv("NRT_THERE"), "|"), nil }}
	var at [2]int
	p.saw = func(v *visit, k byte, b []byte) {
		switch k {
		case cView:
			if b[0] == 1 {
				full = v
				v.send(mScreen, screenState{State: lit}.bytes())
				v.send(mPad, padState{State: padMissing}.bytes())
				v.send(mShare, []byte{1})
			}
		case cScreen:
			s := screenState{State: lit}
			if b[0] == 1 && n == "Garage PC" {
				s = screenState{State: black, Why: "It's black, not off. That screen can't be switched off from here"}
			} else if b[0] == 1 {
				s.State = off
			}
			note("screen %d", b[0])
			time.AfterFunc(1500*time.Millisecond, func() { v.send(mScreen, s.bytes()) })
		case cPadSet:
			note("set up controllers")
			v.send(mPad, padState{State: padInstalling}.bytes())
			time.AfterFunc(3*time.Second, func() { v.send(mPad, padState{State: padReady}.bytes()) })
		case cPad:
			note("controller %x", b)
		case cRestart, cPower:
			note("%c", k)
			v.end()
		case cClip:
			c, err := unpackClip(b)
			note("got clip %q html %d picture %d %v", strings.ReplaceAll(string(c[clipText]), "\x00", ""), len(c[clipHTML]), len(c[clipDIB]), err)
		case cMove:
			at = [2]int{get16(b, 0), get16(b, 1)}
		case cButton:
			note("button %d %d at %d,%d of 1000", b[0], b[1], at[0]*1000/65535, at[1]*1000/65535)
		case cKey:
			note("key %x %d", get16(b, 0), b[5])
		}
	}
	go func() {
		for {
			time.Sleep(200 * time.Millisecond)
			b, err := os.ReadFile(dir + "/do-" + n)
			if err != nil || full == nil {
				continue
			}
			os.Remove(dir + "/do-" + n)
			kind, rest, _ := strings.Cut(strings.TrimSpace(string(b)), " ")
			if kind == "text" {
				c, _ := clip{clipText: wide(rest)}.pack()
				full.send(mClip, c)
			} else {
				full.send(mOffer, []byte(rest))
			}
		}
	}()
}
