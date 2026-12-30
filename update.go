package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// New versions come from the releases on GitHub. Every push that raises the version there is
// tested, built and released by .github/workflows/release.yml, and each PC looks for itself.

// updateFrom is a variable so that tests can put a pretend one here when building.
var updateFrom = "https://github.com/MichaelGaga/NextRoom/releases"

const (
	lookFirst = 20 * time.Second // after starting
	lookEvery = time.Hour
)

// release is what latest.json says about the newest version.
type release struct {
	Version string
	Sum     string // SHA-256 of NextRoom.exe
	Mac     string `json:",omitempty"` // and of NextRoom-Mac.zip
}

var (
	goodVersion = regexp.MustCompile(`^\d{1,3}\.\d{1,3}$`)
	goodSum     = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// number turns 0.6 into 6 and 1.2 into 1002, so versions can be compared.
func number(v string) (n int) {
	var a, b int
	fmt.Sscanf(v, "%d.%d", &a, &b)
	return a*1000 + b
}

func readRelease(b []byte) (r release, err error) {
	if err = json.Unmarshal(b, &r); err != nil {
		return release{}, err
	}
	if !goodVersion.MatchString(r.Version) || !goodSum.MatchString(r.Sum) || r.Mac != "" && !goodSum.MatchString(r.Mac) {
		return release{}, errors.New("latest.json isn't right")
	}
	return r, nil
}

func (r release) newer() bool {
	_, sum := r.mine()
	return sum != "" && number(r.Version) > number(version)
}

// mine is the file for this kind of computer.
func (r release) mine() (name, sum string) {
	if runtime.GOOS == "darwin" {
		return "NextRoom-Mac.zip", r.Mac
	}
	return "NextRoom.exe", r.Sum
}

// newest asks GitHub which version is the newest.
func newest() (release, error) {
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	q, err := http.NewRequestWithContext(ctx, "GET", updateFrom+"/latest/download/latest.json", nil)
	if err != nil {
		return release{}, err
	}
	a, err := http.DefaultClient.Do(q)
	if err != nil {
		return release{}, err
	}
	defer a.Body.Close()
	if a.StatusCode != 200 {
		return release{}, fmt.Errorf("GitHub said %d", a.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, 64<<10))
	if err != nil {
		return release{}, err
	}
	return readRelease(b)
}

// get downloads it. The file is only there if it's exactly what the release says.
func (r release) get(to string) error {
	name, sum := r.mine()
	return fetch("the update", updateFrom+"/download/v"+r.Version+"/"+name, sum, to)
}

// looker finds updates and puts them in at a good moment.
type looker struct {
	poke chan struct{}     // look now
	done chan struct{}     // only tests stop looking
	file func() string     // where to put the download
	skip func(string) bool // versions that didn't work here
	// ready says whether now is a good moment. It's asked every few seconds once there's something to put in.
	ready func() bool
	put   func(r release, file string) error
	found func(release) // told once the download is there
	none  func(error)   // told when a look ends with nothing to put in, and why if it failed
	log   func(string, ...any)
	first time.Duration
	every time.Duration
	check time.Duration
}

func (l *looker) hurry() {
	select {
	case l.poke <- struct{}{}:
	default:
	}
}

func (l *looker) run() {
	wait := l.first
	said := ""
	for {
		select {
		case <-time.After(wait):
		case <-l.poke:
		case <-l.done:
			return
		}
		wait = l.every
		r, err := newest()
		if err != nil {
			if s := err.Error(); s != said { // no internet for a day is one line, not many
				said = s
				l.log("looking for updates: %v", err)
			}
			l.none(err)
			continue
		}
		said = ""
		if !r.newer() || l.skip(r.Version) {
			l.none(nil)
			continue
		}
		file := l.file()
		if err := r.get(file); err != nil {
			l.log("version %s: %v", r.Version, err)
			l.none(err)
			continue
		}
		l.log("version %s is here", r.Version)
		l.found(r)
		for start := time.Now(); !l.ready(); time.Sleep(l.check) {
			if time.Since(start) > 24*time.Hour { // there may be a newer one by now
				break
			}
		}
		if !l.ready() {
			wait = 0
			continue
		}
		if err := l.put(r, file); err != nil {
			l.log("putting in version %s: %v", r.Version, err)
		}
	}
}

// The Update button is always there. It looks for a new version and puts it in.
const (
	updateIdle  = "Update"
	updateLooks = "Checking"
	updateGoes  = "Updating"
)

// lookedFor is what to say when pressing Update found nothing to put in.
func lookedFor(err error) string {
	if err != nil {
		why := "Check this computer's internet"
		if e := (*url.Error)(nil); !errors.As(err, &e) {
			why = sentence(err.Error()) + ". Wait a bit"
		}
		return "Next Room couldn't get updates just now.\n\n" + why + " and press Update again."
	}
	return "You're up to date.\n\nThis computer has Next Room " + version + ", the newest version."
}

// sentence makes a message for the person out of an error.
func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
