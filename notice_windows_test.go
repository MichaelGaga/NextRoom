package main

import (
	"os"
	"testing"
	"time"
)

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
