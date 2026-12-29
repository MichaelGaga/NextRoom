package main

import (
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// The controlled side, apart from what each system does its own way.

// The agent runs as Windows itself, inside the session that's on the screen.

var (
	nowMu sync.Mutex
	now   []*visit
)

const maxVisits = 4

// watchers says who's connected, and whether anyone is controlling rather than just looking.
func watchers() (names string, full bool) {
	nowMu.Lock()
	defer nowMu.Unlock()
	for _, v := range now {
		if v.full.Load() {
			return v.named.Load().(string), true
		}
	}
	for i, v := range now {
		if i > 0 {
			names += ", "
		}
		names += v.named.Load().(string)
	}
	return names, false
}

func everyone() []*visit { nowMu.Lock(); defer nowMu.Unlock(); return append([]*visit{}, now...) }

// shutOut ends the connection of a PC that was just taken off the list.
func shutOut() {
	for {
		time.Sleep(time.Second)
		for _, v := range everyone() {
			if v.pass == "" {
				continue
			}
			if l, err := allowedPCs(); err == nil && findPass(l, v.pass) == nil {
				logf("%s isn't allowed any more", v.from)
				v.end()
			}
		}
		for _, f := range filingNow() {
			if l, err := allowedPCs(); f.pass != "" && err == nil && findPass(l, f.pass) == nil {
				f.c.Close()
			}
		}
	}
}

// question is what the Allow pop-up is asking right now.
var question struct {
	sync.Mutex
	name, ip, code string
	shown          time.Time
	answer         chan int
}

func askPerson(name, ip, code string, gone <-chan struct{}) int {
	a := make(chan int, 1)
	set := func(name, ip, code string, a chan int) {
		question.Lock()
		question.name, question.ip, question.code, question.answer = name, ip, code, a
		question.shown = time.Time{}
		question.Unlock()
		askChanged()
	}
	logf("%s asks to be allowed", ip)
	set(name, ip, code, a)
	defer set("", "", "", nil)
	select {
	case r := <-a:
		return r
	case <-gone:
	case <-time.After(askFor):
	}
	return nobodyCame
}

type settings struct {
	Salt, Key, ID string
	Allowed       []pass
	Cards         map[string]string `json:",omitempty"` // which network cards can wake this PC
}

func readSettings(file string) (settings, bool) {
	var s settings
	b, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(b, &s) != nil {
		return s, false
	}
	salt, e1 := hex.DecodeString(s.Salt)
	key, e2 := hex.DecodeString(s.Key)
	return s, e1 == nil && e2 == nil && len(salt) == 16 && len(key) == 32
}

func writeSettings(s settings) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err := os.WriteFile(settingsFile()+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(settingsFile()+".new", settingsFile())
}

func allowedPCs() (list []pass, err error) {
	err = withSettings(func(s *settings) bool { list = s.Allowed; return false })
	return
}

func disallow(id string) error {
	return withSettings(func(s *settings) bool {
		s.Allowed = slices.DeleteFunc(s.Allowed, func(p pass) bool { return p.ID == id })
		return true
	})
}

// filing is the connections that are moving files right now.
var filing struct {
	sync.Mutex
	list map[*link]bool
}

func filingNow() (out []*link) {
	filing.Lock()
	defer filing.Unlock()
	for l := range filing.list {
		out = append(out, l)
	}
	return
}

// playThere is a connection that only wants to hear this PC. It lasts as long as the same
// PC has its picture open big, so Stop ends the sound too.
func playThere(l *link, from string) {
	logf("%s listens", from)
	missing := 0
	sendSound(l, listenHere, func() bool {
		nowMu.Lock()
		defer nowMu.Unlock()
		for _, v := range now {
			if v.from == from && v.full.Load() {
				missing = 0
				return true
			}
		}
		missing++
		return missing < 3
	}, func(s string) { logf("sound for %s: %s", from, s) })
	logf("%s stopped listening", from)
}

func tellSound(v *visit) { v.send(mSounds) }

var errLockedPC = errors.New("that PC is locked, so sign in there first")

// appendLog adds a line, and starts a new file when the old one gets long.
func appendLog(file, f string, a ...any) {
	st, err := os.Stat(file)
	if err == nil && st.Size() > 1<<20 {
		os.Remove(file)
	}
	w, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer w.Close()
	fmt.Fprintf(w, time.Now().Format("02-Jan-2006 15:04:05 ")+f+"\n", a...)
}

func comeIn(v *visit) {
	nowMu.Lock()
	now = append(now, v)
	if len(now) > maxVisits {
		now[0].end()
	}
	nowMu.Unlock()
	logf("%s connected", v.from)
}

func goOut(v *visit) {
	nowMu.Lock()
	for i, o := range now {
		if o == v {
			now = append(now[:i:i], now[i+1:]...)
			break
		}
	}
	nowMu.Unlock()
	logf("%s left", v.from)
}

func filingStart(l *link) bool {
	filing.Lock()
	if filing.list == nil {
		filing.list = map[*link]bool{}
	}
	many := len(filing.list) >= maxVisits
	if !many {
		filing.list[l] = true
	}
	filing.Unlock()
	if many {
		l.send(mFiles, []byte{1}, []byte("that PC is busy with other files"))
	}
	return !many
}

func filingEnd(l *link) { filing.Lock(); delete(filing.list, l); filing.Unlock() }

// hostDoor lets in whoever knows the password or was allowed.
func hostDoor(cfg *tls.Config, key, salt, about []byte) *door {
	d := newDoor(cfg, key, salt, about, newGuard())
	d.find = func(id string) []byte { l, _ := allowedPCs(); return findPass(l, id) }
	d.room = func() bool { l, err := allowedPCs(); return err == nil && len(l) < maxAllow }
	d.ask = askPerson
	d.keep = func(p pass) error {
		return withSettings(func(s *settings) bool { s.Allowed = admit(s.Allowed, p); return true })
	}
	return d
}

// answerCalls goes on until ln closes.
func answerCalls(ln net.Listener, d *door, serve func(l *link, from string)) {
	slots := make(chan struct{}, 16)
	for {
		c, err := ln.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil {
			logf("accept: %v", err)
			time.Sleep(time.Second)
			continue
		}
		if !isLocal(c.RemoteAddr()) {
			c.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			c.Close()
			continue
		}
		go func() {
			l, err := d.accept(c)
			<-slots
			if err != nil {
				if err == errAllowed {
					logf("%s was allowed", hostOf(c.RemoteAddr()))
				} else if err != errAsked {
					logf("%s turned away: %v", hostOf(c.RemoteAddr()), err)
				}
				c.Close()
				return
			}
			serve(l, hostOf(c.RemoteAddr()))
		}()
	}
}

// tellCopied passes on what was copied here. Files only as an offer.
func tellCopied(c copied, say func(byte, []byte)) {
	if c.shared || c.secret {
		return
	}
	if len(c.files) > 0 {
		go func() {
			_, total, _ := listItems(c.files)
			b, _ := json.Marshal(offer{c.seq, len(c.files), total, filepath.Base(c.files[0])})
			say(mOffer, b)
		}()
		return
	}
	if len(c.clip) == 0 {
		return
	}
	if b, err := c.clip.pack(); err == nil {
		say(mClip, b)
	}
}

func tellScreen(vs []*visit, s screenState) {
	for _, v := range vs {
		v.send(mScreen, s.bytes())
	}
}
