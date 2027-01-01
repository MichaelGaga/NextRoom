package main

import (
	"crypto/tls"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

func pair(t *testing.T, right, typed string, g *guard) (srv *link, cl *link, se, ce error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	salt := randomBytes(16)
	key := passwordKey(right, salt)
	cfg, err := serverTLS()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		c, _ := ln.Accept()
		srv, se = newDoor(cfg, key, salt, info([]byte("0123456789abcdef"), "Study PC"), g).accept(c)
		if se != nil {
			c.Close()
		}
		close(done)
	}()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	cl, ce = prove(c, typed)
	<-done
	return
}

func TestRightPassword(t *testing.T) {
	pw := newPassword()
	s, c, se, ce := pair(t, pw, " "+strings.ToUpper(strings.ReplaceAll(pw, "-", " ")), newGuard())
	if se != nil || ce != nil {
		t.Fatal(se, ce)
	}
	if c.name != "Study PC" || string(c.id) != "0123456789abcdef" {
		t.Fatal(c.name, c.id)
	}
	go s.send(mFrame, u16(1, 2, 3, 4), []byte("hi"))
	k, b, err := c.read(maxMessage, time.Second)
	if err != nil || k != mFrame || get16(b, 3) != 4 || string(b[8:]) != "hi" {
		t.Fatal(k, b, err)
	}
	go c.send(cKey, make([]byte, 100))
	if _, _, err := s.read(64, time.Second); err == nil {
		t.Fatal("too long a message was taken")
	}
}

func TestWrongThenLocked(t *testing.T) {
	g := newGuard()
	now := time.Now()
	g.now = func() time.Time { return now }
	for i := 0; i < maxTries; i++ {
		if _, _, se, ce := pair(t, "aaaa-bbbb-cccc", "nope", g); se != errWrong || ce != errWrong {
			t.Fatal(i, se, ce)
		}
	}
	_, _, _, ce := pair(t, "aaaa-bbbb-cccc", "aaaa-bbbb-cccc", g)
	if l, ok := ce.(errLocked); !ok || l.secs < 29 || l.secs > 31 {
		t.Fatal("not locked:", ce)
	}
	now = now.Add(31 * time.Second)
	if _, _, se, ce := pair(t, "aaaa-bbbb-cccc", "aaaa-bbbb-cccc", g); se != nil || ce != nil {
		t.Fatal(se, ce)
	}
}

// Someone in the middle with their own TLS on each side can't pass the proof along.
func TestMiddleMan(t *testing.T) {
	real, _ := net.Listen("tcp", "127.0.0.1:0")
	salt := randomBytes(16)
	cfg, _ := serverTLS()
	res := make(chan error, 1)
	go func() {
		c, _ := real.Accept()
		_, err := newDoor(cfg, passwordKey("aaaa-bbbb-cccc", salt), salt, info(nil, "x"), newGuard()).accept(c)
		c.Close()
		res <- err
	}()
	mid, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() {
		a, _ := mid.Accept()
		b, _ := net.Dial("tcp", real.Addr().String())
		mcfg, _ := serverTLS()
		ta, tb := tls.Server(a, mcfg), tls.Client(b, &tls.Config{InsecureSkipVerify: true})
		go io.Copy(ta, tb)
		io.Copy(tb, ta)
	}()
	c, _ := net.Dial("tcp", mid.Addr().String())
	if _, err := prove(c, "aaaa-bbbb-cccc"); err == nil {
		t.Fatal("client was fooled")
	}
	if err := <-res; err != errWrong {
		t.Fatal("server was fooled:", err)
	}
}

func TestLocalOnly(t *testing.T) {
	for a, want := range map[string]bool{"192.168.1.5": true, "10.0.0.9": true, "8.8.8.8": false, "fe80::1": true, "127.0.0.1": true, "203.0.113.4": false} {
		if isLocal(&net.TCPAddr{IP: net.ParseIP(a)}) != want {
			t.Error(a)
		}
	}
}

func TestOwnNames(t *testing.T) {
	d := newDevice("10.0.0.5", "x")
	changed := 0
	d.changed = func() { changed++ }
	is := func(what, want string) {
		t.Helper()
		if d.label() != want {
			t.Error(what, d.label(), want)
		}
	}
	is("nothing yet", "10.0.0.5")
	d.Name = "DESKTOP-4F2K"
	is("its own", "DESKTOP-4F2K")
	d.call("  Lounge PC\n")
	is("given", "Lounge PC")
	d.call("DESKTOP-4F2K")
	if d.Alias != "" {
		t.Error("its own name isn't another name")
	}
	d.call(strings.Repeat("é", 60))
	is("long", strings.Repeat("é", 40))
	d.call("")
	is("taken away", "DESKTOP-4F2K")
	if changed != 4 {
		t.Error("not saved each time", changed)
	}
}

func TestPictureReady(t *testing.T) {
	d := newDevice("", "")
	d.live = true
	if d.pictureReady() {
		t.Fatal("connected without a frame")
	}
	d.pic = canvas{w: 1, h: 1, px: make([]byte, 4)}
	if d.pictureReady() {
		t.Fatal("cached picture on reconnect")
	}
	d.shown = true
	if !d.pictureReady() {
		t.Fatal("first frame not shown")
	}
	d.live = false
	if d.pictureReady() {
		t.Fatal("disconnected")
	}
	d.live = true
	d.pic.w = 0
	if d.pictureReady() {
		t.Fatal("zero width")
	}
	d.pic.w, d.pic.h = 1, 0
	if d.pictureReady() {
		t.Fatal("zero height")
	}
}

func TestSideOrder(t *testing.T) {
	pcs := []*device{{}, {live: true}, {}, {}, {live: true}}
	check := func(want ...int) {
		t.Helper()
		got, _ := sideOrder(pcs, pcs[1])
		if !slices.Equal(got, want) {
			t.Fatalf("side order %v, want %v", got, want)
		}
	}
	check(4, 0, 2, 3)
	pcs[2].live = true
	check(2, 4, 0, 3)
	pcs[4].live = false
	check(2, 0, 3, 4)
	pcs[2].live = false
	check(0, 2, 3, 4)
}
