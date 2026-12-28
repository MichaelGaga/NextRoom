package main

import (
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"runtime"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// The agent runs as Windows itself, inside the session that's on the screen.

var (
	nowMu   sync.Mutex
	now     []*visit
	session uint32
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

func agent() {
	atScreen()
	loadPointers()
	set, ok := readSettings(settingsFile())
	if !ok {
		logf("the settings are missing or damaged")
		os.Exit(1)
	}
	salt, _ := hex.DecodeString(set.Salt)
	key, _ := hex.DecodeString(set.Key)
	id, _ := hex.DecodeString(set.ID)
	windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session)
	cfg, err := serverTLS()
	if err != nil {
		logf("certificate: %v", err)
		os.Exit(1)
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		logf("listen: %v", err)
		os.Exit(1)
	}
	name, _ := os.Hostname()
	about := info(id, name)
	logf("agent %s ready in session %d", version, session)
	go func() {
		lightsBack() // if the last one stopped with the screen off
		room.run()
	}()
	go stayAwake()
	go func() { // what the last update left, unless it's still checking that this one works
		time.Sleep(time.Minute)
		if _, err := os.Stat(triedFile()); err != nil {
			tidyUpdate(updateFile(), installedExe()+".old", installedExe()+".new")
		}
	}()
	if extra == "" {
		go agentUpdates.run()
	}
	go pill()
	go shutOut()
	go shareLoop()
	d := newDoor(cfg, key, salt, about, newGuard())
	d.find = func(id string) []byte { l, _ := allowedPCs(); return findPass(l, id) }
	d.room = func() bool { l, err := allowedPCs(); return err == nil && len(l) < maxAllow }
	d.ask = askPerson
	d.keep = func(p pass) error {
		return withSettings(func(s *settings) bool { s.Allowed = admit(s.Allowed, p); return true })
	}
	slots := make(chan struct{}, 16)
	for {
		c, err := ln.Accept()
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
		if askWin != nil {
			pPostMessage.Call(askWin.hwnd, 0x8007, 0, 0)
		}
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

func serve(l *link, from string) {
	k, b, err := l.read(256, 6*time.Second)
	if err != nil {
		l.c.Close()
		return
	}
	if k == cFiles {
		moveFiles(l, from)
		return
	}
	if k == cSound {
		playThere(l, from)
		return
	}
	v := newVisit(l, from)
	v.common(k, b)
	tellWaking(v, "")
	tellScreen([]*visit{v}, room.now())
	tellPads([]*visit{v})
	tellSound(v)
	nowMu.Lock()
	now = append(now, v)
	if len(now) > maxVisits {
		now[0].end()
	}
	nowMu.Unlock()
	logf("%s connected", from)
	go func() {
		runtime.LockOSThread() // never unlocked: this thread moves between desktops
		film(v, &screen{}, func(s string) { logf("%s", s) })
	}()
	hands(v)
	v.end()
	room.left(v)
	nowMu.Lock()
	for i, o := range now {
		if o == v {
			now = append(now[:i:i], now[i+1:]...)
			break
		}
	}
	nowMu.Unlock()
	showPill()
	pokeShare()
	logf("%s left", from)
}

func stayAwake() {
	runtime.LockOSThread()
	pSetExecState.Call(0x80000001) // CONTINUOUS | SYSTEM_REQUIRED
	for {
		time.Sleep(20 * time.Second)
		if _, full := watchers(); full {
			pSetExecState.Call(2) // keep the screen on while someone is controlling it
		}
	}
}

func hands(v *visit) {
	runtime.LockOSThread()
	var d desk
	keys := map[int][2]int{}
	buttons := map[byte]bool{}
	down, up := []uint32{2, 8, 0x20}, []uint32{4, 0x10, 0x40}
	fail := func(err error) {
		if err != nil && v.failed.CompareAndSwap(false, true) {
			v.send(mNote, []byte(err.Error()))
			logf("input on %s: %v", d.name, err)
		}
	}
	pads := newPadRack(openVigem, func(slot int, large, small byte) { v.send(mRumble, []byte{byte(slot), large, small}) }, func(err error) {
		logf("controller: %v", err)
		tellPads([]*visit{v})
	})
	defer pads.close()
	defer func() { // let go of everything
		d.follow()
		for vk, k := range keys {
			keyboard(vk, k[0], k[1] == 1, true)
		}
		for b := range buttons {
			mouse(0, 0, 0, up[b])
		}
	}()
	for {
		k, b, err := v.read(maxClip+1024, 6*time.Second)
		if err != nil {
			return
		}
		if v.common(k, b) {
			if k == cView && !v.full.Load() {
				pads.clear()
			}
			if k == cName || k == cView {
				showPill()
				pokeShare()
				if v.full.Load() {
					pSetExecState.Call(2)
				}
			}
			continue
		}
		if k == cUpdate {
			if len(b) < 9 && number(string(b)) > number(version) {
				agentUpdates.hurry()
			}
			continue
		}
		if k == cScreen && len(b) == 1 {
			room.ask(v, b[0] == 1)
			continue
		}
		if !v.full.Load() { // a mini window only looks
			continue
		}
		if k == cPad {
			if slot, on, r, ok := readPad(b); ok {
				pads.set(slot, on, r)
				v.busy()
			}
			continue
		}
		if k == cPadSet {
			go setUpPads(v)
			continue
		}
		if k == cClip {
			putHere(b)
			continue
		}
		if err := d.follow(); err != nil {
			fail(err)
		}
		switch {
		case k == cMove && len(b) == 4:
			x, y := get16(b, 0), get16(b, 1)
			v.mu.Lock()
			v.putX, v.putY, v.putAt = x, y, time.Now()
			v.mu.Unlock()
			fail(mouse(x, y, 0, 0x8001)) // MOVE | ABSOLUTE
		case k == cButton && len(b) == 2 && b[0] < 3:
			f := up[b[0]]
			if b[1] == 1 {
				f = down[b[0]]
				buttons[b[0]] = true
			} else {
				delete(buttons, b[0])
			}
			fail(mouse(0, 0, 0, f))
		case k == cWheel && len(b) == 2:
			fail(mouse(0, 0, int32(int16(get16(b, 0))), 0x800))
		case k == cKey && len(b) == 6:
			vk, sc := get16(b, 0), get16(b, 1)
			if b[5] == 1 {
				delete(keys, vk)
			} else {
				keys[vk] = [2]int{sc, int(b[4])}
			}
			fail(keyboard(vk, sc, b[4] == 1, b[5] == 1))
		case k == cLock:
			go lockScreen(v)
		case k == cSleep:
			go nap(v)
		case k == cRestart, k == cPower:
			go powerOff(v, k == cRestart)
		}
		v.busy()
	}
}

func lockScreen(v *visit) {
	sys, _ := windows.GetSystemDirectory()
	h, err := asUser(session, sys+`\rundll32.exe`, "user32.dll,LockWorkStation")
	if err == nil {
		windows.WaitForSingleObject(h, 3000)
		windows.CloseHandle(h)
		for i := 0; i < 20; i++ {
			if locked(session) == 1 {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	if ok, _, e := pLockWorkStation.Call(); ok == 0 {
		v.send(mNote, []byte(fmt.Sprintf("couldn't lock: %v, %v", err, e)))
	}
}
