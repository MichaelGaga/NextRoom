// Connecting with no password: this PC asks, someone at the other one presses Allow, and
// from then on the two share a secret key that nobody ever sees or types.
//
// Both screens show the same four digits. They come from this exact TLS session, and each
// side has to commit before it sees the other's half, so someone in the middle gets one
// blind guess and no more.
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	helloKey = "KEY3" // connect with the key from an earlier Allow
	helloAsk = "ASK3" // ask to be allowed
	keyMark  = "\x00key:"
	maxAllow = 12
	askFor   = 5 * time.Minute // long enough to walk to the other room
	askAgain = time.Minute     // after a Don't allow
)

// How a question ends.
const (
	stillAsking = iota
	saidYes
	saidNo
	nobodyCame
	askLater // that many seconds
	askBusy
	askFull
	askBroke
)

var (
	errGone   = errors.New("not allowed any more")
	errNo     = errors.New("someone pressed Don't allow")
	errNobody = errors.New("nobody answered")
	errBusy   = errors.New("already being asked by another PC")
	errFull   = errors.New("that PC already allows as many as it can")
	errBroke  = errors.New("that PC couldn't save it")
)

type errLater struct{ secs int }

func (e errLater) Error() string { return fmt.Sprintf("asked too soon, wait %d seconds", e.secs) }

// pass is one PC that was allowed. The host keeps a list of these.
type pass struct {
	ID, Key, Name string
	Since         time.Time
}

// door is everything the controlled PC needs to decide who comes in.
type door struct {
	cfg              *tls.Config
	key, salt, about []byte
	g                *guard
	find             func(id string) []byte // the key for an allowed PC, or nothing
	room             func() bool            // is there space on the list
	ask              func(name, ip, code string, gone <-chan struct{}) int
	keep             func(p pass) error
	busy             atomic.Bool
	mu               sync.Mutex
	later            map[string]time.Time
}

func newDoor(cfg *tls.Config, key, salt, about []byte, g *guard) *door {
	return &door{cfg: cfg, key: key, salt: salt, about: about, g: g, later: map[string]time.Time{}}
}

func digits(nc, ns, about, bind []byte) string {
	h := sha256.New()
	for _, b := range [][]byte{[]byte("next-room code"), nc, ns, about, bind} {
		h.Write(b)
	}
	return fmt.Sprintf("%04d", binary.BigEndian.Uint64(h.Sum(nil))%10000)
}

// answer is the controlled PC's side of a question.
func (d *door) answer(c *tls.Conn, commit, bind []byte, ip string) error {
	refuse := func(why, secs byte, err error) error {
		c.Write(append([]byte{why, secs}, make([]byte, 32+infoSize)...))
		return err
	}
	if d.ask == nil {
		return errOld
	}
	d.mu.Lock()
	wait := time.Until(d.later[ip])
	d.mu.Unlock()
	if wait > 0 {
		s := int(wait/time.Second) + 1
		return refuse(askLater, byte(s), errLater{s})
	}
	if !d.room() {
		return refuse(askFull, 0, errFull)
	}
	if !d.busy.CompareAndSwap(false, true) {
		return refuse(askBusy, 0, errBusy)
	}
	defer d.busy.Store(false)
	ns := randomBytes(32)
	if _, err := c.Write(append(append([]byte{0, 0}, ns...), d.about...)); err != nil {
		return err
	}
	in := make([]byte, 32+64)
	if _, err := io.ReadFull(c, in); err != nil {
		return err
	}
	nc, name := in[:32], cleanName(in[32:])
	if h := sha256.Sum256(nc); !bytes.Equal(h[:], commit) {
		return errWrong
	}
	if name == "" {
		name = ip
	}
	c.SetDeadline(time.Time{})
	gone, over := make(chan struct{}), make(chan struct{})
	go func() { // it sends nothing more, so anything here means it gave up
		c.Read(make([]byte, 1))
		close(gone)
	}()
	var beats sync.WaitGroup
	beats.Add(1)
	go func() {
		defer beats.Done()
		for {
			select {
			case <-over:
				return
			case <-time.After(2 * time.Second):
				c.SetWriteDeadline(time.Now().Add(5 * time.Second))
				c.Write([]byte{stillAsking})
			}
		}
	}()
	said := d.ask(name, ip, digits(nc, ns, d.about, bind), gone)
	close(over)
	beats.Wait()
	select {
	case <-gone:
		return errors.New("gave up asking")
	default:
	}
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if said != saidYes {
		if said == saidNo {
			d.mu.Lock()
			d.later[ip] = time.Now().Add(askAgain)
			d.mu.Unlock()
		}
		c.Write([]byte{byte(said)})
		if said == saidNo {
			return errNo
		}
		return errNobody
	}
	id, key := randomBytes(16), randomBytes(32)
	if err := d.keep(pass{hex.EncodeToString(id), hex.EncodeToString(key), name, time.Now()}); err != nil {
		c.Write([]byte{askBroke})
		return err
	}
	if _, err := c.Write(append(append([]byte{saidYes}, id...), key...)); err != nil {
		return err
	}
	return errAllowed
}

var errAllowed = errors.New("was allowed")

// askToAllow is the other side: it shows the digits and waits for the answer. What it
// returns goes where a password would.
func askToAllow(addr, name string, show func(code, name string), stop <-chan struct{}) (string, error) {
	raw, err := net.DialTimeout("tcp", net.JoinHostPort(addr, fmt.Sprint(port)), 5*time.Second)
	if err != nil {
		return "", err
	}
	defer raw.Close()
	over := make(chan struct{})
	defer close(over)
	go func() {
		select {
		case <-stop:
			raw.Close()
		case <-over:
		}
	}()
	return askOn(raw, name, show)
}

func askOn(raw net.Conn, name string, show func(code, name string)) (string, error) {
	c := tls.Client(raw, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	c.SetDeadline(time.Now().Add(15 * time.Second))
	if err := c.Handshake(); err != nil {
		return "", err
	}
	bind, err := binding(c)
	if err != nil {
		return "", err
	}
	nc := randomBytes(32)
	commit := sha256.Sum256(nc)
	if _, err := c.Write(append([]byte(helloAsk), commit[:]...)); err != nil {
		return "", err
	}
	r := bufio.NewReader(c)
	in := make([]byte, 34+infoSize)
	if _, err := io.ReadFull(r, in); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return "", errOld
		}
		return "", err
	}
	switch in[0] {
	case 0:
	case askLater:
		return "", errLater{int(in[1])}
	case askBusy:
		return "", errBusy
	case askFull:
		return "", errFull
	default:
		return "", errOld
	}
	ns, about := in[2:34], in[34:]
	if _, err := c.Write(append(append([]byte{}, nc...), info(nil, name)[16:]...)); err != nil {
		return "", err
	}
	show(digits(nc, ns, about, bind), cleanName(about[16:]))
	for {
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		k, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		switch int(k) {
		case stillAsking:
		case saidYes:
			b := make([]byte, 48)
			if _, err := io.ReadFull(r, b); err != nil {
				return "", err
			}
			return keyMark + hex.EncodeToString(b), nil
		case saidNo:
			return "", errNo
		case nobodyCame:
			return "", errNobody
		default:
			return "", errBroke
		}
	}
}

// isKey tells a key from an earlier Allow from a password. Nobody can type the mark.
func isKey(pw string) (id, key []byte, ok bool) {
	b, err := hex.DecodeString(strings.TrimPrefix(pw, keyMark))
	if !strings.HasPrefix(pw, keyMark) || err != nil || len(b) != 48 {
		return nil, nil, false
	}
	return b[:16], b[16:], true
}

// admit puts a newly allowed PC on the list. The same PC allowed twice is listed once.
func admit(list []pass, p pass) []pass {
	out := []pass{}
	for _, o := range list {
		if o.Name != p.Name {
			out = append(out, o)
		}
	}
	return append(out, p)
}

func findPass(list []pass, id string) []byte {
	for _, p := range list {
		if p.ID == id {
			if k, err := hex.DecodeString(p.Key); err == nil && len(k) == 32 {
				return k
			}
		}
	}
	return nil
}
