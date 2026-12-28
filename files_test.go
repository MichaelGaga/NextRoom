package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCleanPath(t *testing.T) {
	for _, p := range []string{"", "..", "../x", "a/../b", "/etc/x", "a//b", "C:/x", "a\\b", "x:y", "nul", "NUL.txt", "a/con", "COM1", "lpt9.log", "COM¹", "a/", "dot.", "space ", "a\x00b", "a\nb", strings.Repeat("a", 3000), "a/./b", "nul .txt", "\xff"} {
		if s, ok := cleanPath(p); ok {
			t.Errorf("%q was let through as %q", p, s)
		}
	}
	for _, p := range []string{"a", "Holiday 2026/día 1.jpg", ".gitignore", "COM10", "console.txt", "a/b/c.tar.gz", "写真.png"} {
		if _, ok := cleanPath(p); !ok {
			t.Errorf("%q was refused", p)
		}
	}
}

func filesPC(t *testing.T) (*pretendPC, string) {
	p := hostPC(t)
	d := t.TempDir()
	p.place = place{desktop: d, temp: t.TempDir(), copied: func(s []string) error { p.asks <- "clip " + strings.Join(s, "|"); return nil }}
	return p, d
}

func tree(t *testing.T) (string, map[string]string) {
	d := t.TempDir()
	r := rand.New(rand.NewSource(1))
	big := make([]byte, 3*chunk+17)
	r.Read(big)
	want := map[string]string{"Holiday/a.txt": "hello", "Holiday/deep/er/big.bin": string(big), "Holiday/empty.txt": "", "Holiday/exact.bin": string(big[:chunk]), "one.txt": "1"}
	for n, s := range want {
		os.MkdirAll(filepath.Dir(filepath.Join(d, n)), 0o755)
		os.WriteFile(filepath.Join(d, n), []byte(s), 0o644)
	}
	os.MkdirAll(filepath.Join(d, "Holiday/nothing here"), 0o755)
	os.Symlink("/etc", filepath.Join(d, "Holiday/link"))
	return d, want
}

// go1 runs one job against a pretend PC on a port that isn't the usual one.
func go1(t *testing.T, p *pretendPC, j *job, temp string) (arrived, error) {
	t.Helper()
	portFor = p.addr
	defer func() { portFor = "" }()
	return j.run("127.0.0.1", "aaaa-bbbb-cccc", temp, nil, func() {})
}

func TestSendFiles(t *testing.T) {
	p, desk := filesPC(t)
	d, want := tree(t)
	j := &job{kind: toDesktop, paths: []string{d + "/Holiday", d + "/one.txt"}}
	got, err := go1(t, p, j, "")
	if err != nil || got.left != 1 { // the link
		t.Fatal(err, got)
	}
	for n, s := range want {
		if b, err := os.ReadFile(filepath.Join(desk, n)); err != nil || string(b) != s {
			t.Error(n, err, len(b))
		}
	}
	if _, err := os.Stat(desk + "/Holiday/nothing here"); err != nil {
		t.Error("empty folder:", err)
	}
	if j.done.Load() != j.total.Load() || j.total.Load() == 0 {
		t.Error("progress", j.done.Load(), j.total.Load())
	}
	a, _ := os.Stat(d + "/one.txt")
	b, _ := os.Stat(desk + "/one.txt")
	if !a.ModTime().Equal(b.ModTime()) {
		t.Error("the date changed")
	}
	// Again: nothing is overwritten.
	os.WriteFile(desk+"/one.txt", []byte("mine"), 0o644)
	if _, err := go1(t, p, &job{kind: toDesktop, paths: []string{d + "/Holiday", d + "/one.txt"}}, ""); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(desk + "/one.txt"); string(b) != "mine" {
		t.Fatal("overwrote a file")
	}
	for n, s := range map[string]string{"one (2).txt": "1", "Holiday (2)/a.txt": "hello"} {
		if b, _ := os.ReadFile(filepath.Join(desk, n)); string(b) != s {
			t.Error(n, string(b))
		}
	}
	if _, err := go1(t, p, &job{kind: toPaste, paths: []string{d + "/one.txt"}}, ""); err != nil {
		t.Fatal(err)
	}
	c := <-p.asks
	if b, _ := os.ReadFile(strings.TrimPrefix(c, "clip ")); string(b) != "1" {
		t.Fatal(c)
	}
}

func TestBringFiles(t *testing.T) {
	p, _ := filesPC(t)
	d, want := tree(t)
	p.place.clip = func(seq uint32) ([]string, error) {
		if seq != 7 {
			return nil, errors.New("something else was copied there since")
		}
		return []string{d + "/Holiday", d + "/one.txt"}, nil
	}
	temp := t.TempDir()
	got, err := go1(t, p, &job{kind: fromThere, offer: offer{Seq: 7}}, temp)
	if err != nil || len(got.roots) != 2 {
		t.Fatal(err, got)
	}
	for n, s := range want {
		if b, _ := os.ReadFile(filepath.Join(filepath.Dir(got.roots[0]), n)); string(b) != s {
			t.Error(n)
		}
	}
	if _, err := go1(t, p, &job{kind: fromThere, offer: offer{Seq: 6}}, temp); err == nil || !strings.Contains(err.Error(), "something else") {
		t.Fatal(err)
	}
}

func TestNoRoomAndCancel(t *testing.T) {
	p, desk := filesPC(t)
	d := t.TempDir()
	os.WriteFile(d+"/big.bin", make([]byte, 60<<20), 0o644)
	p.place.free = func(string) uint64 { return 1 << 20 }
	_, err := go1(t, p, &job{kind: toDesktop, paths: []string{d + "/big.bin"}}, "")
	if err == nil || !strings.Contains(err.Error(), "enough space") {
		t.Fatal("no reason given:", err)
	}
	p.place.free = nil
	slowly := slow(t, p.addr, time.Millisecond, 200)
	real := p.addr
	p.addr = slowly
	j := &job{kind: toDesktop, paths: []string{d + "/big.bin"}}
	go func() { time.Sleep(700 * time.Millisecond); j.cancel() }()
	start := time.Now()
	if _, err := go1(t, p, j, ""); err == nil || time.Since(start) > 4*time.Second {
		t.Fatal("cancel didn't stop it:", err, time.Since(start))
	}
	p.addr = real
	for i := 0; ; i++ {
		es, _ := os.ReadDir(desk)
		if len(es) == 0 {
			break
		}
		if i > 60 {
			t.Fatal("half a file was left behind:", es[0].Name())
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A PC that sends nasty names, or nonsense, gets nowhere.
func TestNastyTree(t *testing.T) {
	parent := t.TempDir()
	dir := parent + "/in"
	os.Mkdir(dir, 0o755)
	var b bytes.Buffer
	b.Write(make([]byte, 12))
	file := func(n string) {
		b.Write(append(putName([]byte{itemFile}, n), make([]byte, 8)...))
		b.Write(binary.BigEndian.AppendUint32(nil, 3))
		b.WriteString("bad")
		b.Write(make([]byte, 4))
	}
	for _, n := range []string{"../out.txt", "/tmp/out.txt", "ok/../../out.txt", "C:\\x", "ok/fine.txt", "ok/fine.txt", "ok"} {
		file(n)
	}
	b.Write([]byte{itemEnd, 0, 0, 0, 0})
	got, err := recvTree(&b, dir, nil, func(int64) {}, func(int) {})
	if err != nil || got.files != 1 || got.left != 6 {
		t.Fatal(err, got)
	}
	if es, _ := os.ReadDir(parent); len(es) != 1 {
		t.Fatal("got out of the folder")
	}
	r := rand.New(rand.NewSource(3))
	for i := 0; i < 300; i++ {
		junk := make([]byte, r.Intn(400))
		r.Read(junk)
		copy(junk, make([]byte, 12))
		recvTree(bytes.NewReader(junk), t.TempDir(), nil, func(int64) {}, func(int) {})
	}
}

func TestFilesOlder(t *testing.T) {
	p := hostPC(t) // knows nothing of files
	if _, err := go1(t, p, &job{kind: toDesktop}, ""); err != errOld {
		t.Fatal(err)
	}
}

func TestFileSpeed(t *testing.T) {
	p, _ := filesPC(t)
	d := t.TempDir()
	b := make([]byte, 400<<20)
	rand.New(rand.NewSource(1)).Read(b[:1<<20])
	os.WriteFile(d+"/big.bin", b, 0o644)
	start := time.Now()
	if _, err := go1(t, p, &job{kind: toDesktop, paths: []string{d + "/big.bin"}}, ""); err != nil {
		t.Fatal(err)
	}
	t.Logf("%.0f MB/s", 400*1.048/time.Since(start).Seconds())
}

func TestClip(t *testing.T) {
	dib := make([]byte, 40+8*4*4)
	le := binary.LittleEndian
	le.PutUint32(dib, 40)
	le.PutUint32(dib[4:], 8)
	le.PutUint32(dib[8:], 4)
	le.PutUint16(dib[14:], 32)
	in := clip{clipText: []byte("h\x00i\x00"), clipHTML: []byte("<b>hi</b>"), clipDIB: dib}
	b, err := in.pack()
	if err != nil {
		t.Fatal(err)
	}
	out, err := unpackClip(b)
	if err != nil || len(out) != 3 || !bytes.Equal(out[clipDIB], dib) || string(out[clipHTML]) != "<b>hi</b>" {
		t.Fatal(err, out)
	}
	le.PutUint32(dib[4:], 9000) // says it's bigger than it is
	b, _ = clip{clipDIB: dib}.pack()
	if _, err := unpackClip(b); err == nil {
		t.Fatal("a lying picture got through")
	}
	if _, err := (clip{clipDIB: make([]byte, fullClip+1)}).pack(); err != errBigClip {
		t.Fatal(err)
	}
	bomb := clipZip().EncodeAll(make([]byte, 300<<20), nil)
	if _, err := unpackClip(bomb); err == nil {
		t.Fatal("a zip bomb got through")
	}
	r := rand.New(rand.NewSource(3))
	for i := 0; i < 2000; i++ {
		x := append([]byte{}, b...)
		x[r.Intn(len(x))] ^= byte(1 + r.Intn(255))
		unpackClip(x)
	}
	_ = io.EOF
}
