package main

import (
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows/registry"
)

func TestIconSize(t *testing.T) {
	if s := unsafe.Sizeof(notifyIcon{}); s != 976 { // what 64-bit Windows expects
		t.Fatal(s)
	}
	if number("0.6") >= number("0.10") || number("1.0") <= number("0.99") {
		t.Fatal("versions compare wrongly")
	}
}

func TestStartWithWindows(t *testing.T) {
	was := startsWithWindows()
	defer startWithWindows(was)
	if err := startWithWindows(true); err != nil || !startsWithWindows() {
		t.Fatal(err)
	}
	k, _ := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	s, _, _ := k.GetStringValue(runName)
	to, _ := keptExe()
	if s != `"`+to+`" --tray` {
		t.Fatal(s)
	}
	me, _ := os.Executable()
	a, _ := os.Stat(me)
	b, err := os.Stat(to)
	if err != nil || a.Size() != b.Size() {
		t.Fatal(err)
	}
	if es, _ := os.ReadDir(filepath.Dir(to)); len(es) != 1 {
		t.Fatal("left something behind")
	}
	// Switched off in Task Manager, then ticked here again.
	x, _, err := registry.CreateKey(registry.CURRENT_USER, approvedKey, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	x.SetBinaryValue(runName, []byte{3, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8})
	if startsWithWindows() {
		t.Fatal("ignores Task Manager")
	}
	if startWithWindows(true) != nil || !startsWithWindows() {
		t.Fatal("can't be ticked again")
	}
	if startWithWindows(false) != nil || startsWithWindows() || startWithWindows(false) != nil {
		t.Fatal("can't be unticked")
	}
}

// Opening the app must leave every PC alone until it's pressed.
func TestOpensUnconnected(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	a, b := newDevice("127.0.0.31", "one"), newDevice("127.0.0.32", "two")
	a.Keep, b.Keep, b.asleep = true, true, true
	defer resting.Delete(b.Addr)
	if err := save([]*device{a, b}); err != nil {
		t.Fatal(err)
	}
	ds := loadSaved()
	if len(ds) != 2 || !ds[0].off || ds[0].why != notConnected || ds[0].doing() != "Connect" {
		t.Fatal("it would connect", ds)
	}
	if ds[1].off || !ds[1].asleep { // already left alone, until Wake
		t.Fatal("the sleeping one", ds[1].off)
	}
	ds[0].join()
	if ds[0].off || ds[0].doing() != "Disconnect" {
		t.Fatal("pressing it does nothing")
	}
	ds[0].leave()
	if !ds[0].off || ds[0].doing() != "Connect" {
		t.Fatal("it stays connected")
	}
}
