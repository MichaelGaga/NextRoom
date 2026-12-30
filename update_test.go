package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReleases(t *testing.T) {
	sum := strings.Repeat("a", 64)
	for b, want := range map[string]bool{
		`{"Version":"1.2","Sum":"` + sum + `"}`:           true,
		`{"Version":"1.2","Sum":"` + sum[1:] + `"}`:       false,
		`{"Version":"1.2/../9","Sum":"` + sum + `"}`:      false,
		`{"Version":"v1.2","Sum":"` + sum + `"}`:          false,
		`{"Version":"","Sum":"` + sum + `"}`:              false,
		`{"Version":"1.2","Sum":"` + sum[1:] + "G" + `"}`: false,
		`<html>`: false, ``: false,
	} {
		if _, err := readRelease([]byte(b)); (err == nil) != want {
			t.Error(b, err)
		}
	}
	order := []string{"0.6", "0.10", "1.0", "1.9", "1.10", "2.0"}
	for i := 1; i < len(order); i++ {
		if number(order[i]) <= number(order[i-1]) {
			t.Error(order[i-1], order[i])
		}
	}
	if (release{Version: version}).newer() || (release{Version: "0.9"}).newer() || !(release{Version: "999.0", Sum: "a", Mac: "a"}).newer() {
		t.Error("newer")
	}
}

// The version in the file's properties has to be the one the app says it is.
func TestVersionInResources(t *testing.T) {
	b, err := os.ReadFile("res/app.rc")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{strings.ReplaceAll(version, ".", ",") + ",0,0", version + ".0.0"} {
		if strings.Count(string(b), s) != 2 {
			t.Error("res/app.rc should say", s, "twice")
		}
	}
}

func TestLooker(t *testing.T) {
	var mu sync.Mutex
	exe, latest, asked := []byte("the new one"), "", 0
	mine, _ := release{}.mine()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/latest/download/latest.json" && latest != "":
			asked++
			w.Write([]byte(latest))
		case r.URL.Path == "/download/v999.1/"+mine:
			w.Write(exe)
		default:
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	was := updateFrom
	updateFrom = s.URL
	ended := make(chan struct{})
	defer func() { updateFrom = was }()
	file := t.TempDir() + "/new.exe"
	ready, skip, found, puts, lines := false, "", 0, 0, 0
	var why []error
	l := &looker{poke: make(chan struct{}, 1), first: time.Millisecond, every: 20 * time.Millisecond, check: 5 * time.Millisecond,
		file:  func() string { return file },
		skip:  func(v string) bool { mu.Lock(); defer mu.Unlock(); return v == skip },
		ready: func() bool { mu.Lock(); defer mu.Unlock(); return ready },
		found: func(release) { mu.Lock(); found++; mu.Unlock() },
		log:   func(string, ...any) { mu.Lock(); lines++; mu.Unlock() },
		none:  func(err error) { mu.Lock(); why = append(why, err); mu.Unlock() },
		put: func(r release, f string) error {
			b, _ := os.ReadFile(f)
			mu.Lock()
			defer mu.Unlock()
			if string(b) != "the new one" || r.Version != "999.1" {
				t.Error(string(b), r)
			}
			puts++
			skip = r.Version
			return errors.New("stays here, so the test can go on")
		}}
	l.done = make(chan struct{})
	go func() { l.run(); close(ended) }()
	defer func() { close(l.done); <-ended }()
	is := func(what string, f func() bool) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); ; time.Sleep(2 * time.Millisecond) {
			mu.Lock()
			ok := f()
			mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(end) {
				t.Fatal(what, found, puts, lines, asked)
			}
		}
	}
	say := func(v string, b []byte) {
		h := sha256.Sum256(b)
		mu.Lock()
		latest = fmt.Sprintf(`{"Version":%q,"Sum":%[2]q,"Mac":%[2]q}`, v, hex.EncodeToString(h[:]))
		asked = 0
		mu.Unlock()
	}
	time.Sleep(100 * time.Millisecond)
	is("no release is one line in the log", func() bool { return lines == 1 && found == 0 && len(why) > 1 && why[len(why)-1] != nil })
	say(version, exe)
	is("the same version", func() bool { return asked > 2 && found == 0 && why[len(why)-1] == nil })
	say("0.1", exe)
	is("an older version", func() bool { return asked > 2 && found == 0 })
	say("999.1", []byte("something else"))
	is("not the file it should be", func() bool { return asked > 2 && found == 0 && why[len(why)-1] != nil })
	if _, err := os.Stat(file); err == nil {
		t.Error("kept a wrong file")
	}
	say("999.1", exe)
	is("found", func() bool { return found == 1 && puts == 0 })
	time.Sleep(60 * time.Millisecond)
	is("waits for a good moment", func() bool { return found == 1 && puts == 0 })
	mu.Lock()
	ready = true
	mu.Unlock()
	is("put in", func() bool { return puts == 1 })
	say("999.1", exe)
	is("not one that didn't work", func() bool { return asked > 2 && puts == 1 })
}
