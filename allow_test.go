package main

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func hostPC(t *testing.T) *pretendPC {
	return startPC(t, "127.0.0.1", "aaaa-bbbb-cccc", "Study PC", 1, func() source { return &pretend{w: 64, h: 64, px: make([]byte, 64*64*4), state: "\x00Default"} })
}

func askPC(t *testing.T, addr, name string) (code, key string, err error) {
	raw, e := net.Dial("tcp", addr)
	if e != nil {
		t.Fatal(e)
	}
	defer raw.Close()
	key, err = askOn(raw, name, func(c, n string) {
		code = c
		if n != "Study PC" {
			t.Error("name", n)
		}
	})
	return
}

func enter(t *testing.T, addr, pw string) error {
	raw, e := net.Dial("tcp", addr)
	if e != nil {
		t.Fatal(e)
	}
	defer raw.Close()
	_, err := prove(raw, pw)
	return err
}

func TestAllow(t *testing.T) {
	p := hostPC(t)
	code, key, err := askPC(t, p.addr, "Lounge laptop")
	if err != nil {
		t.Fatal(err)
	}
	if q := <-p.asks; q != "Lounge laptop "+code || len(code) != 4 {
		t.Fatal("the two screens differ:", q, code)
	}
	if err := enter(t, p.addr, key); err != nil {
		t.Fatal("allowed but not let in:", err)
	}
	if err := enter(t, p.addr, "aaaa-bbbb-cccc"); err != nil {
		t.Fatal("the password stopped working:", err)
	}
	// Allowed twice: listed once, and only the newer key works.
	_, key2, err := askPC(t, p.addr, "Lounge laptop")
	if err != nil || len(p.list) != 1 {
		t.Fatal(err, p.list)
	}
	if err := enter(t, p.addr, key); err != errGone {
		t.Fatal("old key:", err)
	}
	// Somebody who knows which PC is allowed, but not its key.
	bad := key2[:len(key2)-4] + "0000"
	for i := 0; i < maxTries; i++ {
		if err := enter(t, p.addr, bad); err != errWrong {
			t.Fatal(i, err)
		}
	}
	var l errLocked
	if err := enter(t, p.addr, key2); !errors.As(err, &l) {
		t.Fatal("guessing a key isn't slowed down:", err)
	}
	p.door.g.right("127.0.0.1")
	if err := enter(t, p.addr, key2); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.list = nil
	p.mu.Unlock()
	if err := enter(t, p.addr, key2); err != errGone {
		t.Fatal("still let in after being taken off:", err)
	}
}

func TestDontAllow(t *testing.T) {
	p := hostPC(t)
	p.says = saidNo
	if _, key, err := askPC(t, p.addr, "x"); err != errNo || key != "" {
		t.Fatal(err, key)
	}
	var l errLater
	if _, _, err := askPC(t, p.addr, "x"); !errors.As(err, &l) || l.secs < 58 || l.secs > 61 {
		t.Fatal("can nag straight away:", err)
	}
	if len(p.asks) != 1 || len(p.list) != 0 {
		t.Fatal(len(p.asks), p.list)
	}
	if err := enter(t, p.addr, "aaaa-bbbb-cccc"); err != nil {
		t.Fatal("No also stopped the password:", err)
	}
	q := hostPC(t)
	q.says = nobodyCame
	if _, _, err := askPC(t, q.addr, "x"); err != errNobody {
		t.Fatal(err)
	}
}

func TestCancelAndBusy(t *testing.T) {
	p := hostPC(t)
	p.says = stillAsking
	raw, _ := net.Dial("tcp", p.addr)
	shown := make(chan bool, 1)
	ended := make(chan error, 1)
	go func() {
		_, err := askOn(raw, "x", func(string, string) { shown <- true })
		ended <- err
	}()
	<-shown
	<-p.asks
	if _, _, err := askPC(t, p.addr, "y"); err != errBusy {
		t.Fatal("two questions at once:", err)
	}
	time.Sleep(2500 * time.Millisecond) // past a "still waiting"
	raw.Close()
	if err := <-ended; err == nil {
		t.Fatal("cancelled but allowed")
	}
	select {
	case s := <-p.asks:
		if s != "gone" {
			t.Fatal(s)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the pop-up stays up after a cancel")
	}
	time.Sleep(100 * time.Millisecond)
	p.says = saidYes
	if _, _, err := askPC(t, p.addr, "y"); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	for len(p.list) < maxAllow {
		p.list = append(p.list, pass{})
	}
	p.mu.Unlock()
	if _, _, err := askPC(t, p.addr, "z"); err != errFull {
		t.Fatal(err)
	}
}

// Someone in the middle passing everything along shows up as two different numbers.
func TestAllowMiddleMan(t *testing.T) {
	p := hostPC(t)
	differ := 0
	for i := 0; i < 3; i++ {
		mid, _ := net.Listen("tcp", "127.0.0.1:0")
		go func() {
			a, _ := mid.Accept()
			b, _ := net.Dial("tcp", p.addr)
			mcfg, _ := serverTLS()
			ta, tb := tls.Server(a, mcfg), tls.Client(b, &tls.Config{InsecureSkipVerify: true})
			go io.Copy(ta, tb)
			io.Copy(tb, ta)
		}()
		code, _, err := askPC(t, mid.Addr().String(), "x")
		if err != nil {
			t.Fatal(err)
		}
		if q := <-p.asks; q != "x "+code {
			differ++
		}
	}
	if differ < 2 {
		t.Fatal("someone in the middle isn't noticed")
	}
}

// The half that's sent second has to be the one promised first.
func TestSwappedHalf(t *testing.T) {
	p := hostPC(t)
	raw, _ := net.Dial("tcp", p.addr)
	defer raw.Close()
	c := tls.Client(raw, &tls.Config{InsecureSkipVerify: true})
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write(append([]byte(helloAsk), randomBytes(32)...))
	if _, err := io.ReadFull(c, make([]byte, 34+infoSize)); err != nil {
		t.Fatal(err)
	}
	c.Write(make([]byte, 96))
	if _, err := c.Read(make([]byte, 1)); err == nil || len(p.asks) != 0 {
		t.Fatal("a swapped half was taken")
	}
}

func TestAskOlder(t *testing.T) {
	p := hostPC(t)
	p.door.ask = nil // what 0.2 does with a question it doesn't know
	if _, _, err := askPC(t, p.addr, "x"); err != errOld {
		t.Fatal(err)
	}
	if _, _, ok := isKey("key:" + strings.Repeat("00", 48)); ok {
		t.Fatal("a typed password was taken for a key")
	}
}

// A PC that was taken off the list stops trying, and says why.
func TestGone(t *testing.T) {
	p := startPC(t, "10.77.0.41", "pass", "Study PC", 9, func() source {
		return &pretend{w: 64, h: 64, px: make([]byte, 64*64*4), state: "\x00Default"}
	})
	key, err := askToAllow("10.77.0.41", "me", func(string, string) {}, make(chan struct{}))
	if err != nil {
		t.Fatal(err)
	}
	d := newDevice("10.77.0.41", key)
	go d.run()
	wait := func(what string, ok func() bool) {
		for i := 0; i < 100; i++ {
			d.mu.Lock()
			y := ok()
			d.mu.Unlock()
			if y {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("never:", what, d.why)
	}
	wait("connected with the key", func() bool { return d.live && d.shown })
	p.mu.Lock()
	p.list = nil
	p.v.end()
	p.mu.Unlock()
	wait("told it's gone", func() bool { return d.stuck == "gone" })
}
