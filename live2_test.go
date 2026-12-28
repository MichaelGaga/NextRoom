package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func wide(s string) (b []byte) {
	for _, c := range s {
		b = binary.LittleEndian.AppendUint16(b, uint16(c))
	}
	return
}

// Clipboard and files with a real running copy that has Notepad in front: NRT_PW2=...
func TestLiveShare(t *testing.T) {
	pw := os.Getenv("NRT_PW2")
	if pw == "" {
		t.Skip("no running copy")
	}
	got := make(chan []byte, 20)
	d := newDevice("127.0.0.1", pw)
	d.full = true
	d.got = func(k byte, b []byte) { got <- append([]byte{k}, b...) }
	go d.run()
	next := func(want byte) []byte {
		t.Helper()
		for {
			select {
			case b := <-got:
				if b[0] == want {
					return b[1:]
				}
				t.Logf("also got %c %d", b[0], len(b))
			case <-time.After(6 * time.Second):
				t.Fatalf("no %c: %s", want, d.why)
			}
		}
	}
	if b := next(mShare); b[0] != 1 {
		t.Fatal("can't share")
	}
	time.Sleep(300 * time.Millisecond)
	key := func(ks ...int) {
		for _, k := range ks {
			d.send(cKey, append(u16(k, 0), 0, 0))
		}
		for i := len(ks) - 1; i >= 0; i-- {
			d.send(cKey, append(u16(ks[i], 0), 0, 1))
		}
		time.Sleep(150 * time.Millisecond)
	}
	at := func(x, y int) []byte { return u16(x*65536/d.pic.w, y*65536/d.pic.h) }
	d.send(cMove, at(300, 260))
	d.send(cButton, []byte{0, 1})
	d.send(cButton, []byte{0, 0})
	time.Sleep(300 * time.Millisecond)
	// Paste text there, right behind putting it on the clipboard.
	b, _ := clip{clipText: wide("Grüße from here ✓")}.pack()
	d.send(cClip, b)
	key(0x11, 'V')
	key('X')
	// Copy it all there: it should come back.
	key(0x11, 'A')
	key(0x11, 'C')
	c, err := unpackClip(next(mClip))
	if err != nil || !strings.HasSuffix(string(c[clipText]), string(wide("Grüße from here ✓x"))) {
		t.Fatal(err, string(c[clipText]))
	}
	// Files: to the desktop, to the clipboard there, and back again.
	dir := t.TempDir()
	os.MkdirAll(dir+"/Holiday/deep", 0o755)
	os.WriteFile(dir+"/Holiday/deep/día.txt", []byte("sun"), 0o644)
	os.WriteFile(dir+"/one.txt", make([]byte, 3<<20), 0o644)
	ps := []string{dir + "/Holiday", dir + "/one.txt"}
	for _, k := range []byte{toDesktop, toPaste} {
		j := sending(k, ps)
		start := time.Now()
		a, err := j.run("127.0.0.1", pw, "", nil, func() {})
		t.Logf("%c: %v %+v %v", k, err, a, time.Since(start))
		if err != nil {
			t.Fail()
		}
	}
	select {
	case b := <-got:
		t.Errorf("files that came from here were offered back: %c", b[0])
	case <-time.After(700 * time.Millisecond):
	}
	os.WriteFile("/tmp/copyfiles", nil, 0o644) // the script copies files there now
	o, ok := readOffer(next(mOffer))
	t.Logf("offer %+v", o)
	j := bringing(o)
	tmp := t.TempDir()
	a, err := j.run("127.0.0.1", pw, tmp, nil, func() {})
	if !ok || err != nil || len(a.roots) != o.Count {
		t.Fatal(err, a)
	}
	x, _ := os.ReadFile(filepath.Join(filepath.Dir(a.roots[0]), "Holiday/deep/día.txt"))
	if string(x) != "sun" {
		t.Fatal(a, string(x))
	}
	o.Seq++
	if _, err := bringing(o).run("127.0.0.1", pw, tmp, nil, func() {}); err == nil || !strings.Contains(err.Error(), "something else") {
		t.Fatal(err)
	}
}

// Files only, for a copy that runs as the background service.
func TestLiveService(t *testing.T) {
	pw := os.Getenv("NRT_PW3")
	if pw == "" {
		t.Skip("no running copy")
	}
	f := t.TempDir() + "/from the service.txt"
	os.WriteFile(f, []byte("yes"), 0o644)
	for _, k := range []byte{toDesktop, toPaste} {
		a, err := sending(k, []string{f}).run("127.0.0.1", pw, "", nil, func() {})
		if err != nil {
			t.Fatal(err, a)
		}
	}
	d := newDevice("127.0.0.1", pw)
	d.full = true
	can := make(chan bool, 9)
	d.got = func(k byte, b []byte) {
		if k == mShare {
			can <- b[0] == 1
		}
	}
	go d.run()
	select {
	case ok := <-can:
		if !ok {
			t.Fatal("no clipboard")
		}
	case <-time.After(8 * time.Second):
		t.Fatal("no clipboard")
	}
}

// Giving up halfway leaves nothing on the desktop there.
func TestLiveCancel(t *testing.T) {
	pw, desk := os.Getenv("NRT_PW3"), os.Getenv("NRT_DESK")
	if desk == "" {
		t.Skip("no running copy")
	}
	f := t.TempDir() + "/huge.bin"
	os.WriteFile(f, nil, 0o644)
	os.Truncate(f, 8<<30)
	j := sending(toDesktop, []string{f})
	go func() { time.Sleep(1500 * time.Millisecond); j.cancel() }()
	_, err := j.run("127.0.0.1", pw, "", nil, func() {})
	t.Logf("%v after %d MB", err, j.done.Load()>>20)
	if j.done.Load() == 0 || err == nil {
		t.Fatal("never started")
	}
	for i := 0; i < 60; i++ {
		if _, err := os.Stat(desk + "/huge.bin"); err != nil {
			t.Logf("gone after %d ms", i*50)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("half a file was left on the desktop")
}

// What a real running copy says about waking, and when it can't sleep.
func TestLiveWaker(t *testing.T) {
	pw := os.Getenv("NRT_PW3")
	if pw == "" {
		t.Skip("no running copy")
	}
	got := make(chan waker, 9)
	d := newDevice("127.0.0.1", pw)
	d.full = true
	d.got = func(k byte, b []byte) {
		if w, ok := readWaker(b); k == mWaker && ok {
			got <- w
		}
	}
	go d.run()
	next := func() waker {
		select {
		case w := <-got:
			t.Logf("%+v", w)
			return w
		case <-time.After(8 * time.Second):
			t.Fatal("nothing")
		}
		return waker{}
	}
	if w := next(); len(w.Macs) == 0 || w.Why != "" {
		t.Fatal(w)
	}
	d.rest()
	if w := next(); w.Why == "" {
		t.Fatal("no reason")
	}
	time.Sleep(300 * time.Millisecond)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.asleep || !d.live {
		t.Fatal("it's still awake, but isn't shown that way")
	}
}
