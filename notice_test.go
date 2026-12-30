package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestNotice(t *testing.T) {
	f := filepath.Join(t.TempDir(), "notice.json")
	n := loadNotice(f)
	if !n.say("Study PC is controlling this PC") || n.say("Study PC is controlling this PC") || !n.out {
		t.Fatal("says", n)
	}
	now := time.Now()
	if n.step(false, false, now.Add(3*time.Second)) || !n.step(false, false, now.Add(5*time.Second)) || n.out {
		t.Fatal("doesn't shrink", n)
	}
	if n.step(true, false, now.Add(6*time.Second)) || n.step(true, true, now.Add(7*time.Second)) || n.step(true, false, now.Add(8*time.Second)) || !n.step(true, false, now.Add(9*time.Second)) || !n.out {
		t.Fatal("doesn't come back", n)
	}
	if x, y := n.place(1920, 1080, 400, 30); x != 760 || y != 0 {
		t.Error("starts at", x, y)
	}
	n.drag(1920, 1080, 400, 1800, 900)
	n.save()
	n = loadNotice(f)
	if x, y := n.place(1920, 1080, 400, 30); x < 1518 || x > 1520 || y != 1050 {
		t.Error("moved to", x, y)
	}
	if x, y := n.place(1920, 1080, 120, 6); x+60 < 1718 || x+60 > 1720 || y != 1074 {
		t.Error("the line is at", x, y)
	}
}
