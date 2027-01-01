package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestNoticeDock(t *testing.T) {
	file := filepath.Join(t.TempDir(), "notice.json")
	n := loadNotice(file)
	for _, tc := range []struct {
		x, y, left, top int
	}{
		{0, 300, 0, 135},
		{1199, 300, 400, 135},
		{600, 599, 200, 270},
		{600, 0, 200, 0},
	} {
		n.dock(1200, 600, 400, tc.x, tc.y, 200)
		n.save()
		n = loadNotice(file)
		if x, y := n.place(600, 300, 200, 30); x != tc.left || y != tc.top {
			t.Errorf("after docking at %d,%d got %d,%d", tc.x, tc.y, x, y)
		}
		if n.Side != 0 {
			x, y := n.place(600, 300, lineHigh, lineWide)
			if (x != 0 && x != 600-lineHigh) || y != 150-lineWide/2 {
				t.Errorf("side tab at %d,%d", x, y)
			}
		}
	}
}

// TestDemoNotice shows the bar as if someone were connected, to look at it: NRT_NOTE=seconds.
func TestDemoNotice(t *testing.T) {
	if os.Getenv("NRT_NOTE") == "" {
		t.Skip()
	}
	os.Setenv("ProgramFiles", os.TempDir())
	os.MkdirAll(secretDir(), 0o755)
	v := &visit{}
	v.named.Store("Study PC")
	v.full.Store(true)
	nowMu.Lock()
	now = append(now, v)
	nowMu.Unlock()
	go pill()
	long, _ := time.ParseDuration(os.Getenv("NRT_NOTE") + "s")
	time.Sleep(long)
}
