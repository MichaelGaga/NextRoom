// What the window needs on every kind of computer: the saved PCs, the options and the words.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// The remembered PCs. Windows scrambles each password so only this person, on this PC,
// can read it back.
type savedPC struct {
	Name, Addr, ID, Secret string
	Alias                  string `json:",omitempty"`
	Waker                  waker
	Asleep                 bool `json:",omitempty"`
	Quiet                  bool `json:",omitempty"`
}

func savedFile() (string, error) {
	d, err := os.UserConfigDir()
	return filepath.Join(d, "Next Room", "pcs.json"), err
}

func loadSaved() []*device {
	f, err := savedFile()
	if err != nil {
		return nil
	}
	b, err := os.ReadFile(f)
	var list []savedPC
	if err != nil || json.Unmarshal(b, &list) != nil {
		return nil
	}
	var out []*device
	for _, p := range list {
		pw, err := unscramble(p.Secret)
		d := newDevice(p.Addr, pw)
		d.Name, d.Alias, d.ID, d.Keep, d.waker, d.asleep, d.Quiet = p.Name, p.Alias, p.ID, true, p.Waker, p.Asleep, p.Quiet
		if d.asleep {
			resting.Store(d.Addr, true)
		}
		d.off, d.why = !d.asleep, notConnected
		if err != nil || pw == "" {
			d.secret = p.Secret
			d.stuck, d.why = "wrong", "Its saved password can't be read"
		}
		out = append(out, d)
	}
	return out
}

var saving sync.Mutex

func save(ds []*device) error {
	saving.Lock()
	defer saving.Unlock()
	list := []savedPC{}
	for _, d := range ds {
		d.mu.Lock()
		p, pw, keep := savedPC{d.Name, d.Addr, d.ID, d.secret, d.Alias, d.waker, d.asleep, d.Quiet}, d.Password, d.Keep && !d.closed
		d.mu.Unlock()
		if !keep || pw == "" && p.Secret == "" {
			continue
		}
		if pw != "" {
			s, err := scramble(pw)
			if err != nil {
				return err
			}
			p.Secret = s
		}
		list = append(list, p)
	}
	f, err := savedFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(list, "", " ")
	if err := os.WriteFile(f+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(f+".new", f)
}

// options is what the person ticked, for the app on this PC.
type options struct {
	Quits bool // closing the window ends the app instead of leaving it in the tray
	Told  bool // they've been told where it goes
	Kept  int  // the version of the copy that starts with Windows
	Stays bool // no updates
	Ran   int  // the last version that ran

	AltTab bool `json:",omitempty"` // in full screen, Alt+Tab stays with this computer
	Shares bool `json:",omitempty"` // others can control this Mac
}

func optionsFile() (string, error) {
	f, err := savedFile()
	return filepath.Join(filepath.Dir(f), "options.json"), err
}

func loadOptions() (o options) {
	if f, err := optionsFile(); err == nil {
		if b, err := os.ReadFile(f); err == nil {
			json.Unmarshal(b, &o)
		}
	}
	return
}

func (o options) save() error {
	f, err := optionsFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
		return err
	}
	b, _ := json.Marshal(o)
	if err := os.WriteFile(f+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(f+".new", f)
}

// doing is what a PC's left button does. The caller holds the device's lock.
func (d *device) doing() string {
	switch {
	case d.stuck == "gone":
		return "Ask again"
	case d.stuck != "":
		return "New password"
	case d.canWake():
		return "Wake"
	case d.off:
		return "Connect"
	}
	return "Disconnect"
}

// unique drops a second entry for a PC that's already in the list, keeping the newer one.
func unique(ds []*device) []*device {
	last := map[string]*device{}
	for _, d := range ds {
		if d.ID != "" {
			if was := last[d.ID]; was != nil && d.Alias == "" {
				d.Alias = was.Alias // added again, so it keeps the name they gave it
			}
			last[d.ID] = d
		}
	}
	var out []*device
	for _, d := range ds {
		if d.ID != "" && last[d.ID] != d {
			d.mu.Lock()
			d.closed = true
			d.mu.Unlock()
			d.hangUp()
			continue
		}
		out = append(out, d)
	}
	return out
}

func whyNot(err error, name string) string {
	var l errLater
	switch {
	case errors.Is(err, errNo):
		return "Someone pressed Don't allow on " + name + "."
	case errors.Is(err, errNobody):
		return "Nobody pressed Allow on " + name + " within five minutes. Ask again when someone's there."
	case errors.Is(err, errBusy):
		return "Another PC is already asking " + name + ". Answer that one first."
	case errors.Is(err, errFull):
		return name + " already allows 12 PCs. Remove one under Allowed PCs there first."
	case errors.Is(err, errOld):
		return name + " has an older version. Open Next Room " + version + " there first, or use its password."
	case errors.Is(err, errBroke):
		return name + " couldn't save it. Use its password for now."
	case errors.As(err, &l):
		return fmt.Sprintf("Someone just pressed Don't allow on %s. You can ask again in %d seconds.", name, l.secs)
	}
	return "Couldn't reach " + name + ". Check that it's on, then ask again."
}

// spaced makes the number easy to remember on the way to the other room.
func spaced(code string) string {
	if len(code) != 4 {
		return code
	}
	return code[:2] + " " + code[2:]
}

// grid picks how many cards go side by side so that all of them fit without scrolling.
func grid(n, W, H, gap, foot int) (cols, cw, ch int) {
	for c := 1; c <= max(n, 1); c++ {
		rows := (n + c - 1) / c
		wd := (W - gap*(c+1)) / c
		ht := wd * 9 / 16
		if most := (H-gap*(rows+1))/max(rows, 1) - foot; ht > most {
			ht = most
			wd = ht * 16 / 9
		}
		if wd > cw {
			cols, cw, ch = c, wd, ht
		}
	}
	return max(cols, 1), max(cw, 10), max(ch, 10)
}

type copied struct {
	seq            uint32
	secret, shared bool
	files          []string
	clip           clip
}
