package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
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

func scramble(s string) (string, error) {
	in := []byte(s)
	a := windows.DataBlob{Size: uint32(len(in)), Data: &in[0]}
	var b windows.DataBlob
	if err := windows.CryptProtectData(&a, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &b); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(b.Data)))
	return base64.StdEncoding.EncodeToString(unsafe.Slice(b.Data, b.Size)), nil
}

func unscramble(s string) (string, error) {
	in, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(in) == 0 {
		return "", errPicture
	}
	a := windows.DataBlob{Size: uint32(len(in)), Data: &in[0]}
	var b windows.DataBlob
	if err := windows.CryptUnprotectData(&a, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &b); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(b.Data)))
	return string(unsafe.Slice(b.Data, b.Size)), nil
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
