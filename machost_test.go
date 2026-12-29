//go:build darwin

package main

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"
)

// TestDemoHost controls the app that's running on this Mac. NRT_HOST is the file with its password.
func TestDemoHost(t *testing.T) {
	f := os.Getenv("NRT_HOST")
	if f == "" {
		t.Skip()
	}
	pw, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	addr := "127.0.0.1"
	d := newDevice(addr, string(pw))
	var mu sync.Mutex
	var notes []string
	clips := map[byte]string{}
	d.got = func(k byte, b []byte) {
		mu.Lock()
		defer mu.Unlock()
		if c, err := unpackClip(b); k == mClip && err == nil {
			clips[k] = fromWide(c[clipText])
		} else {
			clips[k] = string(b)
		}
	}
	go d.run()
	defer func() { d.set(func() { d.closed = true }); d.hangUp() }()
	d.view(true)
	state := func() (fps float64, w, h int, stuck string) {
		d.mu.Lock()
		defer d.mu.Unlock()
		notes = d.notes
		return d.fps, d.pic.w, d.pic.h, d.stuck
	}
	shot := func(n string) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.pic.w > 0 {
			t.Log(n, "dots:", dots(d.pic.px, d.pic.w, d.pic.h))
		}
		if d.pic.w == 0 {
			t.Log("no picture for", n)
			return
		}
		im := image.NewRGBA(image.Rect(0, 0, d.pic.w, d.pic.h))
		for i := 0; i+3 < len(d.pic.px) && i+3 < len(im.Pix); i += 4 {
			im.Pix[i], im.Pix[i+1], im.Pix[i+2], im.Pix[i+3] = d.pic.px[i+2], d.pic.px[i+1], d.pic.px[i], 255
		}
		o, _ := os.Create("shots/" + n + ".png")
		png.Encode(o, im)
		o.Close()
	}
	wait := func(what string, ok func() bool) bool {
		for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			state()
			if ok() {
				t.Log("ok:", what)
				return true
			}
		}
		_, w, h, s := state()
		t.Error("never: ", what, w, h, s, notes)
		return false
	}
	press := func(vk, scan int, up byte) { d.send(cKey, append(u16(vk, scan), 0, up)) }
	tap := func(vk int) { press(vk, 0, 0); press(vk, 0, 1); time.Sleep(40 * time.Millisecond) }
	own := newMacScreen()
	stop := make(chan bool)
	go func() { // the same screen, copied here
		seen, dotty := 0, 0
		for {
			select {
			case <-stop:
				t.Log("own copies", seen, "with dots", dotty)
				own.close()
				close(stop)
				return
			default:
			}
			if _, ok := own.wait(200 * time.Millisecond); !ok {
				continue
			}
			px, w, h, err := own.shoot()
			if err != nil {
				continue
			}
			seen++
			if l := dots(px, w, h); l != "" {
				if dotty++; dotty < 6 {
					t.Log("own copy has dots", l)
				}
			}
		}
	}()
	defer func() { stop <- true; <-stop }()
	wait("a picture", func() bool { _, w, _, _ := state(); return w > 0 })
	time.Sleep(2 * time.Second)
	shot("20-screen")
	_, w, h, _ := state()
	t.Log("screen", w, h)
	d.send(cMove, u16(20000, 30000))
	time.Sleep(500 * time.Millisecond)
	d.send(cMove, u16(40000, 45000))
	time.Sleep(700 * time.Millisecond)
	d.mu.Lock()
	t.Log("pointer", d.px, d.py, "shape", d.shape)
	d.mu.Unlock()
	// Something to type in.
	exec.Command("open", "-a", "TextEdit", "shots/type.txt").Run()
	time.Sleep(4 * time.Second)
	for _, c := range "HELLO" {
		tap(int(c))
	}
	press(0x10, 0x2A, 0)
	tap('1') // !
	press(0x10, 0x2A, 1)
	time.Sleep(time.Second)
	shot("21-typed")
	exec.Command("screencapture", "-x", "shots/21-typed-here.png").Run()
	press(0x11, 0x1D, 0)
	tap('A')
	tap('C')
	press(0x11, 0x1D, 1)
	wait("what was copied there", func() bool { mu.Lock(); defer mu.Unlock(); return clips[mClip] == "hello!" || clips[mClip] == "Hello!" })
	mu.Lock()
	t.Logf("%q", clips)
	mu.Unlock()
	b, _ := clip{clipText: toWide("from the other computer")}.pack()
	d.send(cClip, b)
	time.Sleep(500 * time.Millisecond)
	out, _ := exec.Command("pbpaste").Output()
	if string(out) != "from the other computer" {
		t.Errorf("clipboard %q", out)
	}
	press(0x11, 0x1D, 0)
	tap('V')
	press(0x11, 0x1D, 1)
	time.Sleep(time.Second)
	shot("22-pasted")
	// Files both ways.
	os.WriteFile("out/a note.txt", []byte("a note"), 0o644)
	j := sending(toDesktop, []string{"out/a note.txt"})
	if got, err := j.run(addr, string(pw), t.TempDir(), diskSpace, func() {}); err != nil {
		t.Error("sending", err, got)
	}
	home, _ := os.UserHomeDir()
	if b, err := os.ReadFile(home + "/Desktop/a note.txt"); string(b) != "a note" {
		t.Error("on the desktop", err)
	}
	exec.Command("osascript", "-e", `set the clipboard to POSIX file "`+home+`/Desktop/a note.txt"`).Run()
	for i := 0; i < 8; i++ { // a copy that comes in steps can't be missed
		wait("offer after offer", func() bool { mu.Lock(); defer mu.Unlock(); return clips[mOffer] != "" })
		mu.Lock()
		delete(clips, mOffer)
		mu.Unlock()
		exec.Command("osascript", "-e", `set the clipboard to POSIX file "`+home+`/Desktop/a note.txt"`).Run()
	}
	if wait("an offer of files", func() bool { mu.Lock(); defer mu.Unlock(); return clips[mOffer] != "" }) {
		mu.Lock()
		o, ok := readOffer([]byte(clips[mOffer]))
		mu.Unlock()
		got, err := bringing(o).run(addr, string(pw), t.TempDir(), diskSpace, func() {})
		t.Log("brought", ok, o, got, err)
		if err != nil {
			t.Error(err)
		}
	}
	// Black, with the copy still showing everything.
	d.send(cScreen, []byte{1})
	wait("a black screen", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.screen.State == black })
	time.Sleep(time.Second)
	exec.Command("screencapture", "-x", "shots/23-dark-here.png").Run()
	shot("23-dark")
	d.send(cScreen, []byte{0})
	wait("a lit screen", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.screen.State == lit })
	// Sound.
	if l, err := dial(addr, string(pw)); err == nil {
		l.send(cSound)
		go exec.Command("afplay", "/System/Library/Sounds/Submarine.aiff").Run()
		n, loud := 0, 0
		for end := time.Now().Add(4 * time.Second); time.Now().Before(end); {
			k, b, err := l.read(1<<20, 5*time.Second)
			if err != nil {
				t.Error("sound", err)
				break
			}
			if k == mNote {
				t.Log("sound:", string(b))
			}
			if k == mSound {
				n += len(b) / 4
				for _, x := range b {
					if x != 0 {
						loud++
					}
				}
			}
		}
		t.Log("sound frames", n, "not silent", loud)
		l.c.Close()
	}
	fps := 0.0
	exec.Command("open", "-a", "TextEdit").Run()
	for i := 0; i < 60; i++ {
		tap('A' + i%26)
		if f, _, _, _ := state(); f > fps {
			fps = f
		}
	}
	d.mu.Lock()
	t.Log("most pictures a second", fps, "\n"+d.report(time.Now()))
	d.mu.Unlock()
	d.send(cLock, nil)
	time.Sleep(4 * time.Second)
	d.mu.Lock()
	t.Log("locked:", d.locked, "sharing notes:", notes)
	d.mu.Unlock()
	shot("24-locked")
}

// dots finds lone dark dots that come back every 64 across.
func dots(px []byte, w, h int) (l string) {
	light := func(o int) bool { return px[o] > 170 && px[o+1] > 170 && px[o+2] > 170 }
	for y := 0; y < h; y++ {
		for at := 0; at < square; at++ {
			n := 0
			for x := at; x+1 < w; x += square {
				if o := (y*w + x) * 4; x > 0 && light(o-4) && light(o+4) && int(px[o+1])+60 < int(px[o-3]) {
					n++
				}
			}
			if n >= 5 {
				l += fmt.Sprintf(" row %d from %d: %d", y, at, n)
			}
		}
	}
	return
}
