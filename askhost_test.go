package main

import (
	"os"
	"testing"
	"time"
)

// Asks a real running copy: NRT_ASK=name go test -run RealAsk, then press the button there.
func TestRealAsk(t *testing.T) {
	name := os.Getenv("NRT_ASK")
	if name == "" {
		t.Skip("no running copy")
	}
	key, err := askToAllow("127.0.0.1", name, func(code, n string) { t.Log("number", code, "from", n) }, make(chan struct{}))
	t.Log("answer:", err, len(key))
	if f := os.Getenv("NRT_KEYFILE"); err == nil && f != "" {
		os.WriteFile(f, []byte(key), 0o600)
	}
}

// Stays connected with that key until it's taken off the list there.
func TestRealGone(t *testing.T) {
	b, err := os.ReadFile(os.Getenv("NRT_KEYFILE"))
	if err != nil {
		t.Skip("no key")
	}
	d := newDevice("127.0.0.1", string(b))
	go d.run()
	was, start := "", time.Now()
	for time.Since(start) < 25*time.Second {
		d.mu.Lock()
		now := d.why
		if d.live && d.shown {
			now = "live"
		}
		stuck := d.stuck
		d.mu.Unlock()
		if now != was {
			t.Logf("%.1fs %s", time.Since(start).Seconds(), now)
			was = now
		}
		if stuck != "" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}
