// Moving files and folders between two PCs. It runs on a connection of its own, so the
// picture keeps going. Nothing the other side sends can land outside the folder it's meant
// for, and nothing already there is ever overwritten.
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	toDesktop = 'D' // dropped: goes on that PC's desktop
	toPaste   = 'P' // copied here: goes on that PC's clipboard
	fromThere = 'G' // copied there: comes here

	itemEnd  = 0
	itemDir  = 1
	itemFile = 2
	chunk    = 256 << 10
	broken   = 0xFFFFFFFF
	maxPath  = 2000
)

var errCancelled = errors.New("cancelled")

// cleanPath turns a path from the other side into one that's safe under a folder here.
func cleanPath(p string) (string, bool) {
	if p == "" || len(p) > maxPath || !utf8.ValidString(p) {
		return "", false
	}
	parts := strings.Split(p, "/")
	for _, s := range parts {
		if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "\\:*?\"<>|") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") {
			return "", false
		}
		for _, r := range s {
			if r < 32 {
				return "", false
			}
		}
		base := strings.ToUpper(strings.TrimRight(strings.SplitN(s, ".", 2)[0], " "))
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return "", false
		}
		if r := []rune(base); len(r) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && strings.ContainsRune("0123456789¹²³", r[3]) {
			return "", false
		}
	}
	return filepath.Join(parts...), true
}

type item struct {
	path, name string
	dir        bool
	size       int64
}

// listItems finds everything under the given files and folders. Links are left out, since
// they could lead anywhere, or round in a circle.
func listItems(paths []string) (items []item, total int64, left int) {
	for _, root := range paths {
		root = filepath.Clean(root)
		base := filepath.Base(root)
		filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				left++
				return nil
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				left++
				return nil
			}
			name := base
			if rel != "." {
				name += "/" + filepath.ToSlash(rel)
			}
			if d.IsDir() {
				items = append(items, item{p, name, true, 0})
				return nil
			}
			i, err := d.Info()
			if err == nil && i.Mode()&fs.ModeIrregular != 0 { // some cloud folders look like this
				i, err = os.Stat(p)
			}
			if err != nil || i.Mode()&^fs.ModePerm&^fs.ModeIrregular != 0 {
				left++
				return nil
			}
			items = append(items, item{p, name, false, i.Size()})
			total += i.Size()
			return nil
		})
	}
	return
}

func putName(b []byte, s string) []byte {
	return append(binary.BigEndian.AppendUint16(b, uint16(len(s))), s...)
}

// sendTree sends files and folders. A file that can't be read is left out and counted.
func sendTree(to io.Writer, paths []string, start func(total int64), moved func(n int)) error {
	items, total, left := listItems(paths)
	start(total)
	w := bufio.NewWriterSize(to, chunk+64)
	files := 0
	for _, it := range items {
		if !it.dir {
			files++
		}
	}
	head := binary.BigEndian.AppendUint64(nil, uint64(total))
	if _, err := w.Write(binary.BigEndian.AppendUint32(head, uint32(files))); err != nil {
		return err
	}
	buf := make([]byte, 4+chunk)
	for _, it := range items {
		if len(it.name) > maxPath {
			left++
			continue
		}
		if it.dir {
			if _, err := w.Write(putName([]byte{itemDir}, it.name)); err != nil {
				return err
			}
			continue
		}
		f, err := os.Open(it.path)
		if err != nil {
			left++
			moved(int(it.size))
			continue
		}
		var when int64
		if i, err := f.Stat(); err == nil {
			when = i.ModTime().UnixNano()
		}
		_, err = w.Write(binary.BigEndian.AppendUint64(putName([]byte{itemFile}, it.name), uint64(when)))
		for err == nil {
			n, rerr := io.ReadFull(f, buf[4:])
			if n > 0 {
				binary.BigEndian.PutUint32(buf, uint32(n))
				if _, err = w.Write(buf[:4+n]); err != nil {
					break
				}
				moved(n)
			}
			if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
				_, err = w.Write([]byte{0, 0, 0, 0})
				break
			}
			if rerr != nil {
				left++
				_, err = w.Write(binary.BigEndian.AppendUint32(nil, broken))
				break
			}
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	if _, err := w.Write(binary.BigEndian.AppendUint32([]byte{itemEnd}, uint32(left))); err != nil {
		return err
	}
	return w.Flush()
}

type arrived struct {
	roots []string // what now stands in the folder, one per thing that was copied
	files int
	left  int
}

// recvTree puts what sendTree sends into dir. If it can't finish, it takes away what it made.
func recvTree(from io.Reader, dir string, free func(string) uint64, start func(total int64), moved func(n int)) (got arrived, err error) {
	defer func() {
		if err != nil {
			for _, r := range got.roots {
				os.RemoveAll(r)
			}
			got.roots = nil
		}
	}()
	r := bufio.NewReaderSize(from, chunk+64)
	var h [12]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	total := binary.BigEndian.Uint64(h[:])
	if total > 1<<60 {
		return got, errors.New("the other PC sent something that makes no sense")
	}
	start(int64(total))
	if free != nil {
		if f := free(dir); f < total+100<<20 {
			return got, fmt.Errorf("there isn't enough space: it needs %s and only %s is free", size(int64(total)), size(int64(f)))
		}
	}
	names := map[string]string{} // first part of each path, and what it's called here
	place := func(name string, isDir bool) (path string, f *os.File, err error) {
		p, ok := cleanPath(name)
		if !ok {
			return "", nil, errors.New("bad name")
		}
		first, _, nested := strings.Cut(name, "/")
		root, seen := names[first]
		if !seen {
			if root, f, err = newRoot(dir, first, isDir || nested); err != nil {
				return "", nil, err
			}
			names[first] = root
			got.roots = append(got.roots, root)
			if !nested {
				return root, f, nil
			}
		} else if !nested {
			return "", nil, errors.New("sent twice")
		}
		path = filepath.Join(root, strings.TrimPrefix(p, first))
		if isDir {
			return path, nil, os.MkdirAll(path, 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", nil, err
		}
		f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		return path, f, err
	}
	buf := make([]byte, chunk)
	for {
		var k byte
		if k, err = r.ReadByte(); err != nil {
			return
		}
		var n [8]byte
		if k == itemEnd {
			if _, err = io.ReadFull(r, n[:4]); err == nil {
				got.left += int(binary.BigEndian.Uint32(n[:4]))
			}
			return
		}
		if k != itemDir && k != itemFile {
			return got, errors.New("the other PC sent something that makes no sense")
		}
		if _, err = io.ReadFull(r, n[:2]); err != nil {
			return
		}
		b := make([]byte, binary.BigEndian.Uint16(n[:2]))
		if _, err = io.ReadFull(r, b); err != nil {
			return
		}
		if k == itemDir {
			if _, _, e := place(string(b), true); e != nil {
				got.left++
			}
			continue
		}
		if _, err = io.ReadFull(r, n[:]); err != nil {
			return
		}
		when := time.Unix(0, int64(binary.BigEndian.Uint64(n[:])))
		path, f, e := place(string(b), false)
		if e != nil {
			got.left++
			f = nil
		}
		for err == nil {
			if _, err = io.ReadFull(r, n[:4]); err != nil {
				break
			}
			c := binary.BigEndian.Uint32(n[:4])
			if c == 0 {
				if f != nil {
					if err = f.Close(); err == nil {
						os.Chtimes(path, when, when)
						got.files++
					}
					f = nil
				}
				break
			}
			if c == broken { // the sender has counted it
				if f != nil {
					f.Close()
					os.Remove(path)
					f = nil
				}
				break
			}
			if c > chunk {
				err = errors.New("the other PC sent something that makes no sense")
				break
			}
			if _, err = io.ReadFull(r, buf[:c]); err != nil {
				break
			}
			if f != nil {
				if _, err = f.Write(buf[:c]); err != nil {
					err = fmt.Errorf("saving %s: %w", filepath.Base(path), err)
				}
			}
			moved(int(c))
		}
		if f != nil {
			f.Close()
		}
		if err != nil {
			return
		}
	}
}

// newRoot makes a new file or folder, adding a number if the name is taken.
func newRoot(dir, name string, isDir bool) (string, *os.File, error) {
	ext := filepath.Ext(name)
	if isDir || ext == name {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	for i := 1; i < 1000; i++ {
		n := name
		if i > 1 {
			n = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		p := filepath.Join(dir, n)
		var f *os.File
		var err error
		if isDir {
			err = os.Mkdir(p, 0o755)
		} else {
			f, err = os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		}
		if err == nil {
			return p, f, nil
		}
		if _, e := os.Lstat(p); e != nil { // not simply taken
			return "", nil, err
		}
	}
	return "", nil, errors.New("the name is taken")
}

func size(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d bytes", n)
	case n < 1e6:
		return fmt.Sprintf("%.0f KB", float64(n)/1e3)
	case n < 1e9:
		return fmt.Sprintf("%.0f MB", float64(n)/1e6)
	}
	return fmt.Sprintf("%.1f GB", float64(n)/1e9)
}

func things(n int, name string) string {
	if n == 1 && name != "" {
		return name
	}
	if n == 1 {
		return "1 item"
	}
	return fmt.Sprintf("%d items", n) // some may be folders
}

// ---- The controlled PC's side. It runs as the person signed in there, never as Windows
// itself, so it can only reach what they can.

type place struct {
	desktop string
	temp    string
	copied  func(paths []string) error         // puts files on the clipboard
	clip    func(seq uint32) ([]string, error) // the files on the clipboard, if it's still that one
	free    func(dir string) uint64
}

func reply(w io.Writer, bad bool, text string) error {
	b := binary.BigEndian.AppendUint32([]byte{b2i(bad)}, uint32(len(text)))
	_, err := w.Write(append(b, text...))
	return err
}

func readReply(r io.Reader) (bad bool, text string, err error) {
	var h [5]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	n := binary.BigEndian.Uint32(h[1:])
	if n > 4096 {
		return false, "", errors.New("too long")
	}
	b := make([]byte, n)
	_, err = io.ReadFull(r, b)
	return h[0] != 0, cleanName(b), err
}

func serveFiles(r io.Reader, w io.Writer, p place) error {
	var op [1]byte
	if _, err := io.ReadFull(r, op[:]); err != nil {
		return err
	}
	none := func(int64) {}
	switch op[0] {
	case toDesktop, toPaste:
		dir, err := p.desktop, error(nil)
		if op[0] == toPaste {
			dir, err = staging(p.temp)
		}
		var got arrived
		if err == nil {
			got, err = recvTree(r, dir, p.free, none, func(int) {})
		}
		if err == nil && len(got.roots) == 0 {
			err = errors.New("nothing could be copied")
		}
		if err == nil && op[0] == toPaste {
			err = p.copied(got.roots)
		}
		if err != nil {
			if op[0] == toPaste && dir != "" {
				os.RemoveAll(dir)
			}
			reply(w, true, plain(err))
			// Take in what's still coming, so the reason gets across before the line closes.
			done := make(chan struct{})
			go func() { io.Copy(io.Discard, r); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
			return err
		}
		return reply(w, false, fmt.Sprint(got.left))
	case fromThere:
		var b [4]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return err
		}
		paths, err := p.clip(binary.BigEndian.Uint32(b[:]))
		if err != nil {
			reply(w, true, plain(err))
			return err
		}
		if err := reply(w, false, ""); err != nil {
			return err
		}
		return sendTree(w, paths, none, func(int) {})
	}
	return errors.New("unknown request")
}

// plain leaves out where on the disk a problem was.
func plain(err error) string {
	var p *fs.PathError
	if errors.As(err, &p) {
		return p.Err.Error()
	}
	return err.Error()
}

// staging makes a folder for files on their way to a clipboard, and clears out old ones.
func staging(temp string) (string, error) {
	home := filepath.Join(temp, "Next Room files")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", err
	}
	tidyUp(temp)
	return os.MkdirTemp(home, "")
}

// tidyUp removes files that were pasted, or not, more than a day ago.
func tidyUp(temp string) {
	home := filepath.Join(temp, "Next Room files")
	es, _ := os.ReadDir(home)
	for _, e := range es {
		if i, err := e.Info(); err == nil && time.Since(i.ModTime()) > 24*time.Hour {
			os.RemoveAll(filepath.Join(home, e.Name()))
		}
	}
}

// relay passes bytes between the network and the part that runs as the person there.
func relay(l *link, in io.WriteCloser, out io.Reader, kill func()) {
	c := patient{l.c}
	l.c.SetReadDeadline(time.Time{}) // it's silent while files go the other way
	over := make(chan struct{})
	defer close(over)
	go func() {
		io.Copy(in, struct{ io.Reader }{l.r})
		in.Close() // the other side finished, or gave up
		select {
		case <-over:
		case <-time.After(10 * time.Second):
			kill()
		}
	}()
	io.Copy(c, struct{ io.Reader }{out})
	l.c.CloseWrite()
}

func buffered(r *bufio.Reader) io.Reader { return io.LimitReader(r, int64(r.Buffered())) }

// patient gives each read and write two minutes, however long the whole thing takes.
type patient struct{ net.Conn }

func (p patient) Read(b []byte) (int, error) {
	p.SetReadDeadline(time.Now().Add(2 * time.Minute))
	return p.Conn.Read(b)
}
func (p patient) Write(b []byte) (int, error) {
	p.SetWriteDeadline(time.Now().Add(2 * time.Minute))
	return p.Conn.Write(b)
}

// ---- The controlling PC's side.

// offer says which files are on the other PC's clipboard.
type offer struct {
	Seq   uint32
	Count int
	Size  int64
	Name  string
}

func readOffer(b []byte) (o offer, ok bool) {
	if len(b) > 4096 || json.Unmarshal(b, &o) != nil || o.Count < 1 || o.Size < 0 {
		return o, false
	}
	o.Name = cleanName([]byte(o.Name))
	return o, true
}

// job is one lot of files on its way.
type job struct {
	kind        byte
	paths       []string // here
	offer       offer
	name        string
	done, total atomic.Int64
	began       time.Time
	left        int
	mu          sync.Mutex
	l           *link
	state       int // see below
	err         error
	ended       time.Time
	pasted      bool // Ctrl+V was pressed there already
	folder      string
	after       func(j *job, got arrived)
}

const (
	jobWaiting = iota
	jobGoing
	jobDone
	jobFailed
)

func (j *job) set(state int, err error) {
	j.mu.Lock()
	if j.state < jobDone {
		j.state, j.err = state, err
		if state >= jobDone {
			j.ended = time.Now()
		}
	}
	j.mu.Unlock()
}

func (j *job) now() (int, error) { j.mu.Lock(); defer j.mu.Unlock(); return j.state, j.err }

func (j *job) cancel() {
	j.set(jobFailed, errCancelled)
	j.mu.Lock()
	if j.l != nil {
		j.l.c.Close()
	}
	j.mu.Unlock()
}

func openFiles(addr, pw string) (*link, error) {
	l, err := dial(addr, pw)
	if err != nil {
		return nil, err
	}
	if err = l.send(cFiles); err == nil {
		var k byte
		var b []byte
		k, b, err = l.read(maxMessage, 10*time.Second)
		switch {
		case err != nil:
		case k != mFiles || len(b) == 0:
			err = errOld // it took this for a visitor and started filming
		case b[0] != 0:
			err = errors.New(cleanName(b[1:]))
		}
	}
	if err != nil {
		l.c.Close()
		return nil, err
	}
	return l, nil
}

// run does the job. temp is where files for this PC's clipboard go.
func (j *job) run(addr, pw, temp string, free func(string) uint64, tick func()) (got arrived, err error) {
	l, err := openFiles(addr, pw)
	if err != nil {
		return got, err
	}
	defer l.c.Close()
	j.mu.Lock()
	j.l = l
	over := j.state >= jobDone
	j.began = time.Now()
	j.mu.Unlock()
	if over {
		return got, errCancelled
	}
	last := time.Now()
	start := func(n int64) { j.total.Store(n); tick() }
	moved := func(n int) {
		j.done.Add(int64(n))
		if time.Since(last) > 150*time.Millisecond {
			last = time.Now()
			tick()
		}
	}
	c := patient{l.c}
	if j.kind == fromThere {
		if _, err := c.Write(binary.BigEndian.AppendUint32([]byte{fromThere}, j.offer.Seq)); err != nil {
			return got, err
		}
		in := io.MultiReader(buffered(l.r), c)
		bad, text, err := readReply(in)
		if err != nil {
			return got, err
		}
		if bad {
			return got, errors.New(text)
		}
		dir, err := staging(temp)
		if err != nil {
			return got, err
		}
		if got, err = recvTree(in, dir, free, start, moved); err == nil && len(got.roots) == 0 {
			err = errors.New("nothing could be copied")
		}
		if err != nil {
			os.RemoveAll(dir)
		}
		return got, err
	}
	// The answer can come early, when that PC has no room for it.
	type answer struct {
		bad  bool
		text string
		err  error
	}
	ans := make(chan answer, 1)
	go func() {
		// It says nothing until everything is there, so there's no time limit on this read.
		l.c.SetReadDeadline(time.Time{})
		bad, text, err := readReply(l.r)
		if bad {
			l.c.SetWriteDeadline(time.Now()) // stop sending
		}
		ans <- answer{bad, text, err}
	}()
	_, werr := c.Write([]byte{j.kind})
	if werr == nil {
		werr = sendTree(c, j.paths, start, moved)
	}
	wait := 2 * time.Minute
	if werr != nil {
		wait = 2 * time.Second
	}
	select {
	case a := <-ans:
		switch {
		case a.err != nil && werr != nil:
			return got, werr
		case a.err != nil:
			return got, a.err
		case a.bad:
			return got, errors.New(a.text)
		}
		fmt.Sscan(a.text, &got.left)
		return got, nil
	case <-time.After(wait):
		if werr == nil {
			werr = errors.New("no answer")
		}
		return got, werr
	}
}
