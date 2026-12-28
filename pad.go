package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

// An Xbox controller plugged into this PC works on the PC being controlled, where games see
// an ordinary Xbox 360 controller. Its driver (ViGEmBus) goes on that PC only when asked for.

const (
	maxPads  = 4
	padEvery = 4 * time.Millisecond // how often a controller is read
)

// padReport is what a controller says, laid out the way Windows and the driver both have it:
// buttons, two triggers, then left x, left y, right x, right y.
type padReport [12]byte

// padState is what the controlled PC says about its side.
type padState struct {
	State string // missing, installing, ready
	Why   string `json:",omitempty"`
}

const (
	padMissing    = "missing"
	padInstalling = "installing"
	padReady      = "ready"
)

func readPadState(b []byte) (s padState, ok bool) {
	if len(b) > 1024 || json.Unmarshal(b, &s) != nil || s.State != padMissing && s.State != padInstalling && s.State != padReady {
		return padState{}, false
	}
	s.Why = cleanName([]byte(s.Why))
	return s, true
}

func (s padState) bytes() []byte { b, _ := json.Marshal(s); return b }

func padMessage(slot int, on bool, r padReport) []byte {
	return append([]byte{byte(slot), b2i(on)}, r[:]...)
}

func readPad(b []byte) (slot int, on bool, r padReport, ok bool) {
	if len(b) != 2+len(r) || b[0] >= maxPads || b[1] > 1 {
		return
	}
	copy(r[:], b[2:])
	return int(b[0]), b[1] == 1, r, true
}

// padBus is where made-up controllers get plugged in. The real one is the driver.
type padBus interface {
	plug(rumble func(large, small byte)) (madePad, error)
	close()
}
type madePad interface {
	send(padReport) error
	unplug()
}

// padRack is one visitor's controllers on the controlled PC. Plugging one in can take a
// second, so it has its own goroutine, which always works from the newest state.
type padRack struct {
	mu   sync.Mutex
	want [maxPads]struct {
		on bool
		r  padReport
	}
	running, closed bool
	poke            chan struct{}
	open            func() (padBus, error)
	rumble          func(slot int, large, small byte)
	trouble         func(error)
}

func newPadRack(open func() (padBus, error), rumble func(int, byte, byte), trouble func(error)) *padRack {
	return &padRack{poke: make(chan struct{}, 1), open: open, rumble: rumble, trouble: trouble}
}

func (p *padRack) change(f func()) {
	p.mu.Lock()
	f()
	start := !p.running && !p.closed
	for i := range p.want {
		if start && p.want[i].on {
			p.running = true
			go p.run()
			break
		}
	}
	p.mu.Unlock()
	select {
	case p.poke <- struct{}{}:
	default:
	}
}

func (p *padRack) set(slot int, on bool, r padReport) {
	p.change(func() { p.want[slot].on, p.want[slot].r = on, r })
}
func (p *padRack) clear() { p.change(func() { clear(p.want[:]) }) }
func (p *padRack) close() { p.change(func() { clear(p.want[:]); p.closed = true }) }

// run ends when nothing is plugged in any more. Closing the bus unplugs whatever is left.
func (p *padRack) run() {
	var bus padBus
	var pads [maxPads]madePad
	var last [maxPads]padReport
	defer func() {
		for _, m := range pads {
			if m != nil {
				m.unplug()
			}
		}
		if bus != nil {
			bus.close()
		}
	}()
	failed := func(err error) {
		p.trouble(err)
		for i := range pads {
			if pads[i] != nil {
				pads[i].unplug()
				pads[i] = nil
			}
		}
		if bus != nil {
			bus.close()
			bus = nil
		}
		time.Sleep(time.Second)
	}
	for {
		p.mu.Lock()
		want, any := p.want, false
		for _, w := range want {
			any = any || w.on
		}
		if !any {
			p.running = false
			p.mu.Unlock()
			return
		}
		p.mu.Unlock()
		if bus == nil {
			b, err := p.open()
			if err != nil {
				failed(err)
				continue
			}
			bus = b
		}
		var err error
		for i, w := range want {
			if !w.on {
				if pads[i] != nil {
					pads[i].unplug()
					pads[i] = nil
				}
				continue
			}
			fresh := pads[i] == nil
			if fresh {
				if pads[i], err = bus.plug(func(l, s byte) { p.rumble(i, l, s) }); err != nil {
					pads[i] = nil
					break
				}
			}
			if fresh || w.r != last[i] {
				if err = pads[i].send(w.r); err != nil {
					break
				}
				last[i] = w.r
			}
		}
		if err != nil {
			failed(err)
			continue
		}
		<-p.poke
	}
}

// padReader is where this PC's own controllers are read.
type padReader interface {
	read(slot int) (r padReport, ok bool)
	rumble(slot int, large, small byte)
}

// padDesk reads this PC's controllers and passes them on to the PC in the big picture.
type padDesk struct {
	from padReader
	// who says which PC is in the big picture, if any, and whether this window is in front.
	who  func() (d *device, front bool)
	news func(count int) // how many are plugged in here

	to      *device
	since   time.Time // which connection the sent ones went to
	views   int
	sent    [maxPads]padReport
	on      [maxPads]bool // told the other side it's there
	here    [maxPads]bool
	looked  [maxPads]time.Time
	shaking [maxPads]bool
	count   int
}

// step does one round and says how long to wait for the next.
func (p *padDesk) step(now time.Time) time.Duration {
	d, front := p.who()
	var since time.Time
	ready, views := false, 0
	if d != nil {
		d.mu.Lock()
		since, views, ready = d.since, d.views, d.live && d.full && d.pad.State == padReady
		shake := d.shake
		d.shake = nil
		d.mu.Unlock()
		for _, s := range shake {
			if front && ready && int(s[0]) < maxPads && p.on[s[0]] {
				p.from.rumble(int(s[0]), s[1], s[2])
				p.shaking[s[0]] = s[1] != 0 || s[2] != 0
			}
		}
	}
	if d != p.to || since != p.since || views != p.views || !ready { // the old one lets go of its own when its picture closes
		p.to, p.since, p.views = d, since, views
		clear(p.on[:])
	}
	n, busy := 0, false
	for i := range p.here {
		var r padReport
		// Looking for one that isn't there is slow, so that's done now and then.
		if p.here[i] || now.Sub(p.looked[i]) > 1500*time.Millisecond {
			p.looked[i] = now
			r, p.here[i] = p.from.read(i)
		}
		if p.here[i] {
			n++
		}
		if p.shaking[i] && (!front || !ready || !p.here[i]) {
			p.from.rumble(i, 0, 0)
			p.shaking[i] = false
		}
		if !ready {
			continue
		}
		if !front { // it's being used for something else here
			r = padReport{}
		}
		if p.here[i] != p.on[i] && (p.on[i] || front) || p.on[i] && r != p.sent[i] {
			p.on[i], p.sent[i] = p.here[i], r
			d.send(cPad, padMessage(i, p.here[i], r))
		}
		busy = busy || p.on[i]
	}
	if n != p.count {
		p.count = n
		p.news(n)
	}
	if busy && front {
		return padEvery
	}
	return 100 * time.Millisecond
}

func (p *padDesk) run() {
	for {
		time.Sleep(p.step(time.Now()))
	}
}

// padLine is what to say beside the buttons about controllers. The caller holds d.mu.
func (d *device) padLine(here int) string {
	switch {
	case !d.live || d.pad.State == "":
		return ""
	case d.pad.State == padInstalling:
		return "Setting up the Xbox controller there"
	case d.pad.Why != "":
		return d.pad.Why
	case here > 0 && d.pad.State == padMissing:
		return "Xbox controller found. Press Controller to use it there."
	case here == 1:
		return "Your Xbox controller works there"
	case here > 1:
		return "Your Xbox controllers work there"
	}
	return ""
}

// padAsk is what pressing Controller says, and whether it's a question about setting it up.
// The caller holds d.mu.
func (d *device) padAsk(here int) (text string, ask bool) {
	n := d.label()
	switch {
	case d.pad.State == padInstalling:
		return "It's being set up on " + n + " now. That can take a minute.", false
	case d.pad.State == padMissing:
		return "Set up Xbox controllers on " + n + "?\n\nGames there need a small free driver called ViGEmBus, made and signed by Nefarius Software. " +
			"Next Room downloads it from its maker's GitHub page and installs it on that PC. It stays there until you uninstall it.\n\nIts maker stopped updating it in 2023.", true
	case here == 0:
		return "Plug an Xbox controller into this PC, or connect it with Bluetooth. Games on " + n + " will see it straight away.", false
	}
	return "Your controller works on " + n + " while this window is in front. Games there see an Xbox 360 controller.\n\nIf a game doesn't notice it, start the game again.", false
}

// fetch downloads a file and keeps it only if it's exactly the one expected.
func fetch(url, sum, to string) error {
	ctx, stop := context.WithTimeout(context.Background(), 4*time.Minute)
	defer stop()
	q, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	r, err := http.DefaultClient.Do(q)
	if err != nil {
		return errors.New("That PC couldn't download the controller driver. Is it on the internet?")
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("The controller driver couldn't be downloaded (%d)", r.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		return errors.New("The download of the controller driver broke off. Try again")
	}
	if s := sha256.Sum256(b); hex.EncodeToString(s[:]) != sum {
		return errors.New("The controller driver isn't the file it should be, so it wasn't installed")
	}
	return os.WriteFile(to, b, 0o700)
}
