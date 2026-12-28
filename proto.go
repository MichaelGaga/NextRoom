// The connection: TLS 1.3, then a password proof in both directions that is tied to
// this exact TLS session, so nobody in the middle can pass it along.
package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	port       = 47850
	hello      = "NRT2" // connect
	who        = "WHO2" // only ask its name
	maxTries   = 3
	lockFor    = 30 * time.Second
	iterations = 200000
	maxMessage = 32 << 20
	letters    = "abcdefghjkmnpqrstuvwxyz23456789"
)

// Messages. Upper case goes from the controlled PC, lower case goes to it.
const (
	mFrame   = 'F' // see frame()
	mState   = 'D' // locked 0/1/2, desktop name
	mPointer = 'C' // shape, moved by someone else, x, y 0..65535
	mSpeed   = 'S' // copy ms, pack ms, drawn-after ms, quality, uint16 each
	mPad     = 'P' // whether controllers can work there, see pad.go
	mRumble  = 'J' // controller number, large motor, small motor
	mScreen  = 'Z' // whether its own screen is on, see dark.go
	mHow     = 'Y' // text: how it copies its screen
	mPong    = 'G' // whatever the ping held
	mNote    = 'N' // text for a problem
	mBeat    = 'H'
	mStop    = 'X' // someone there pressed Stop
	mWaker   = 'W' // how to wake it, see wake.go
	mShare   = 'R' // 1 when the clipboard and files can be shared, 0 when not
	mClip    = 'T' // what was just copied there
	mOffer   = 'O' // files that were just copied there
	mSounds  = 'B' // it can send its sound
	mSound   = 'A' // on a sound connection: what it plays, or nothing when it goes quiet
	mFiles   = 'L' // the answer to cFiles: 0, or 1 and why not
	cName    = 'n' // this PC's name
	cView    = 'v' // 0 mini, 1 full
	cAck     = 'a' // frame number
	cMove    = 'm' // x,y 0..65535
	cButton  = 'b' // 0 left 1 right 2 middle, down
	cWheel   = 'w' // int16
	cKey     = 'k' // vk uint16, scan uint16, extended, up
	cLock    = 'l'
	cPing    = 'g'
	cSleep   = 'z'
	cUpdate  = 'u' // this PC's version, so the other can look for an update if it's behind
	cPad     = 'j' // controller number, plugged in, what it says
	cPadSet  = 'i' // install the driver controllers need
	cScreen  = 's' // 1 turn that PC's own screen off, 0 on
	cRestart = 'r'
	cPower   = 'p' // shut down
	cClip    = 't' // put this on the clipboard there
	cFiles   = 'f' // this connection is for files, see files.go
	cSound   = 'h' // this connection is for sound, see sound.go
)

const infoSize = 16 + 64 // id, name

// info is how a PC introduces itself before any password.
func info(id []byte, name string) []byte {
	b := make([]byte, infoSize)
	copy(b, id)
	for len(name) > 64 {
		_, n := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-n]
	}
	copy(b[16:], name)
	return b
}

func cleanName(b []byte) string {
	s := strings.TrimRight(string(b), "\x00")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 || r == 127 || r == utf8.RuneError {
			return -1
		}
		return r
	}, s))
}

var errWrong = errors.New("wrong password")
var errAsked = errors.New("only asked for the name")
var errOld = errors.New("older version")

type errLocked struct{ secs int }

func (e errLocked) Error() string { return fmt.Sprintf("too many tries, wait %d seconds", e.secs) }

func newPassword() string {
	var b strings.Builder
	for i := 0; i < 12; i++ {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		if err != nil {
			panic(err)
		}
		b.WriteByte(letters[n.Int64()])
	}
	return b.String()
}

// Dashes, spaces and capitals don't matter when it's typed.
func tidy(pw string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToLower(strings.TrimSpace(pw)))
}

func passwordKey(pw string, salt []byte) []byte {
	k, err := pbkdf2.Key(sha256.New, tidy(pw), salt, iterations, 32)
	if err != nil {
		panic(err)
	}
	return k
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func proof(key []byte, side string, nc, ns, about, bind []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(side))
	m.Write(nc)
	m.Write(ns)
	m.Write(about)
	m.Write(bind)
	return m.Sum(nil)
}

func serverTLS() (*tls.Config, error) {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	t := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().AddDate(10, 0, 0)}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &k.PublicKey, k)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: k}}}, nil
}

type guard struct {
	mu    sync.Mutex
	tries map[string]int
	until map[string]time.Time
	now   func() time.Time
}

func newGuard() *guard {
	return &guard{tries: map[string]int{}, until: map[string]time.Time{}, now: time.Now}
}
func (g *guard) wait(ip string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if d := g.until[ip].Sub(g.now()); d > 0 {
		return int(d/time.Second) + 1
	}
	return 0
}

// begin counts a try before it is checked, so tries sent side by side can't slip past.
func (g *guard) begin(ip string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if d := g.until[ip].Sub(g.now()); d > 0 {
		return int(d/time.Second) + 1
	}
	g.tries[ip]++
	if g.tries[ip] >= maxTries {
		g.tries[ip] = 0
		g.until[ip] = g.now().Add(lockFor)
	}
	return 0
}
func (g *guard) right(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.tries, ip)
	delete(g.until, ip)
}

type link struct {
	id   []byte // of the controlled PC
	pass string // on the controlled PC: which Allow this came in on, if any
	name string
	c    *tls.Conn
	r    *bufio.Reader
	mu   sync.Mutex
}

func (l *link) send(kind byte, parts ...[]byte) error {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	b := make([]byte, 5, 5+n)
	b[0] = kind
	binary.BigEndian.PutUint32(b[1:], uint32(n))
	for _, p := range parts {
		b = append(b, p...)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.c.SetWriteDeadline(time.Now().Add(15*time.Second + time.Duration(n)*2*time.Microsecond))
	_, err := l.c.Write(b)
	return err
}

func (l *link) read(limit int, wait time.Duration) (byte, []byte, error) {
	l.c.SetReadDeadline(time.Now().Add(wait))
	var h [5]byte
	if _, err := io.ReadFull(l.r, h[:]); err != nil {
		return 0, nil, err
	}
	n := int(binary.BigEndian.Uint32(h[1:]))
	if n > limit {
		return 0, nil, errors.New("message too long")
	}
	if n > 1<<18 { // a big one on slow Wi-Fi needs longer
		l.c.SetReadDeadline(time.Now().Add(wait + time.Duration(n)*2*time.Microsecond))
	}
	b := make([]byte, n)
	_, err := io.ReadFull(l.r, b)
	return h[0], b, err
}

func binding(c *tls.Conn) ([]byte, error) {
	st := c.ConnectionState()
	return st.ExportKeyingMaterial("next-room", nil, 32)
}

func hostOf(a net.Addr) string { h, _, _ := net.SplitHostPort(a.String()); return h }

// Only PCs on a home network may even start.
func isLocal(a net.Addr) bool {
	h := hostOf(a)
	if i := strings.IndexByte(h, '%'); i >= 0 {
		h = h[:i]
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast())
}

func (d *door) accept(raw net.Conn) (*link, error) {
	key, about, g := d.key, d.about, d.g
	c := tls.Server(raw, d.cfg)
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if err := c.Handshake(); err != nil {
		return nil, err
	}
	bind, err := binding(c)
	if err != nil {
		return nil, err
	}
	in := make([]byte, 36)
	if _, err := io.ReadFull(c, in); err != nil {
		return nil, err
	}
	if string(in[:4]) == who {
		c.Write(about)
		return nil, errAsked
	}
	ip := hostOf(raw.RemoteAddr())
	from := ""
	switch string(in[:4]) {
	case hello:
	case helloAsk:
		return nil, d.answer(c, in[4:], bind, ip)
	case helloKey:
		id := make([]byte, 16)
		if _, err := io.ReadFull(c, id); err != nil {
			return nil, err
		}
		from, key = hex.EncodeToString(id), nil
		if d.find != nil {
			key = d.find(from)
		}
		if key == nil {
			c.Write(append([]byte{3, 0}, make([]byte, 48+infoSize)...))
			return nil, errGone
		}
	default:
		return nil, errOld
	}
	if s := g.wait(ip); s > 0 {
		c.Write(append([]byte{2, byte(s)}, make([]byte, 48+infoSize)...))
		return nil, errLocked{s}
	}
	ns := randomBytes(32)
	if _, err := c.Write(append(append(append([]byte{0, 0}, d.salt...), ns...), about...)); err != nil {
		return nil, err
	}
	mac := make([]byte, 32)
	if _, err := io.ReadFull(c, mac); err != nil {
		return nil, err
	}
	if s := g.begin(ip); s > 0 {
		c.Write(append([]byte{2, byte(s)}, make([]byte, 32)...))
		return nil, errLocked{s}
	}
	if !hmac.Equal(mac, proof(key, "client", in[4:], ns, about, bind)) {
		c.Write(append([]byte{1, 0}, make([]byte, 32)...))
		return nil, errWrong
	}
	g.right(ip)
	if _, err := c.Write(append([]byte{0, 0}, proof(key, "server", in[4:], ns, about, bind)...)); err != nil {
		return nil, err
	}
	c.SetDeadline(time.Time{})
	return &link{c: c, r: bufio.NewReaderSize(c, 1<<16), pass: from}, nil
}

var portFor string // set by tests: the whole address to use instead

func dial(addr, pw string) (*link, error) {
	to := net.JoinHostPort(addr, fmt.Sprint(port))
	if portFor != "" {
		to = portFor
	}
	raw, err := net.DialTimeout("tcp", to, 5*time.Second)
	if err != nil {
		return nil, err
	}
	l, err := prove(raw, pw)
	if err != nil {
		raw.Close()
	}
	return l, err
}

func prove(raw net.Conn, pw string) (*link, error) {
	if id, key, ok := isKey(pw); ok {
		return proveKey(raw, id, func([]byte) []byte { return key })
	}
	return proveKey(raw, nil, func(salt []byte) []byte { return passwordKey(pw, salt) })
}

// proveKey connects. With an id it uses the key from an earlier Allow, without one the password.
func proveKey(raw net.Conn, id []byte, keyFor func(salt []byte) []byte) (*link, error) {
	// The certificate is made fresh each time; the password proof below is what's trusted.
	c := tls.Client(raw, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	c.SetDeadline(time.Now().Add(15 * time.Second))
	if err := c.Handshake(); err != nil {
		return nil, err
	}
	bind, err := binding(c)
	if err != nil {
		return nil, err
	}
	nc := randomBytes(32)
	first := append([]byte(hello), nc...)
	if id != nil {
		first = append(append([]byte(helloKey), nc...), id...)
	}
	if _, err := c.Write(first); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(c, 1<<16)
	in := make([]byte, 50+infoSize)
	if _, err := io.ReadFull(r, in); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, errOld
		}
		return nil, err
	}
	ns, about := in[18:50], in[50:]
	switch in[0] {
	case 2:
		return nil, errLocked{int(in[1])}
	case 3:
		return nil, errGone
	}
	key := keyFor(in[2:18])
	if _, err := c.Write(proof(key, "client", nc, ns, about, bind)); err != nil {
		return nil, err
	}
	out := make([]byte, 34)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	switch {
	case out[0] == 2:
		return nil, errLocked{int(out[1])}
	case out[0] != 0:
		return nil, errWrong
	case !hmac.Equal(out[2:], proof(key, "server", nc, ns, about, bind)):
		return nil, errors.New("that PC couldn't prove it knows the password")
	}
	c.SetDeadline(time.Time{})
	return &link{c: c, r: r, id: about[:16], name: cleanName(about[16:])}, nil
}

func u16(v ...int) []byte {
	b := make([]byte, 0, 2*len(v))
	for _, x := range v {
		b = binary.BigEndian.AppendUint16(b, uint16(x))
	}
	return b
}
func get16(b []byte, i int) int { return int(binary.BigEndian.Uint16(b[2*i:])) }

type found struct {
	addr, name string
	id         string
}

// askWho gets a PC's name and number, with no password.
func askWho(addr string) (found, error) {
	raw, err := net.DialTimeout("tcp", net.JoinHostPort(addr, fmt.Sprint(port)), 700*time.Millisecond)
	if err != nil {
		return found{}, err
	}
	defer raw.Close()
	c := tls.Client(raw, &tls.Config{MinVersion: tls.VersionTLS13, InsecureSkipVerify: true})
	c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write(append([]byte(who), make([]byte, 32)...)); err != nil {
		return found{}, err
	}
	b := make([]byte, infoSize)
	if _, err := io.ReadFull(c, b); err != nil {
		return found{}, errOld
	}
	return found{addr, cleanName(b[16:]), hex.EncodeToString(b[:16])}, nil
}

// lookAround asks every address next to this PC's own, so no firewall question comes up here.
func lookAround(mine []string) []found {
	var mu sync.Mutex
	var out []found
	var wg sync.WaitGroup
	seen := map[string]bool{}
	for _, a := range mine {
		seen[a] = true
	}
	slots := make(chan struct{}, 128)
	for _, a := range mine {
		ip := net.ParseIP(a).To4()
		if ip == nil {
			continue
		}
		for n := 1; n < 255; n++ {
			addr := fmt.Sprintf("%d.%d.%d.%d", ip[0], ip[1], ip[2], n)
			if _, quiet := resting.Load(addr); quiet || seen[addr] {
				continue
			}
			seen[addr] = true
			wg.Add(1)
			slots <- struct{}{}
			go func() {
				defer func() { <-slots; wg.Done() }()
				f, err := askWho(addr)
				if err == errOld {
					f = found{addr: addr}
				} else if err != nil {
					return
				}
				mu.Lock()
				out = append(out, f)
				mu.Unlock()
			}()
		}
	}
	wg.Wait()
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}
