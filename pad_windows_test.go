package main

import (
	"encoding/hex"
	"fmt"
	"testing"
)

// These are what the driver maker's own C headers come out as.
func TestDriverMessages(t *testing.T) {
	r := padReport{0x10, 0x10, 7, 8, 1, 0, 2, 0, 3, 0, 0xFC, 0xFF}
	got := []string{fmt.Sprintf("%x %x %x %x %x %x", vigemPlug, vigemUnplug, vigemVersion, vigemWait, vigemNotify, vigemReport)}
	for _, b := range [][]byte{words(3, 0, 0, 0, 0, 0x5E, 0x04, 0x8E, 0x02), words(3), words(1), words(3), words(3, 0, 0, 0, 0), words(3, r[:]...)} {
		got = append(got, hex.EncodeToString(b))
	}
	want := []string{"2aa004 2aa008 2aa00c 2aa010 2ae804 2aa808",
		"1000000003000000000000005e048e02", "0800000003000000", "0800000001000000", "0800000003000000", "0c0000000300000000000000",
		"1400000003000000101007080100020003" + "00fcff"}
	for i := range want {
		if got[i] != want[i] {
			t.Error(i, got[i], want[i])
		}
	}
}

func TestNoDriver(t *testing.T) {
	if s := padsHere(); s.State != padMissing {
		t.Error(s)
	}
	if b, err := openVigem(); err == nil {
		b.close()
		t.Error("opened a driver that isn't there")
	}
	x := openXinput()
	if x == nil {
		t.Fatal("no way to read controllers")
	}
	for i := 0; i < maxPads; i++ {
		if r, ok := x.read(i); ok {
			t.Error("a controller in", i, r)
		}
		x.rumble(i, 0, 0)
	}
}
