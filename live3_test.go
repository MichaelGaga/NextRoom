package main

import (
	"os"
	"testing"
	"time"
)

// The stand-in for Windows can do neither part, so it has to say so and stay as it was.
func TestLiveDark(t *testing.T) {
	pw := os.Getenv("NRT_PW4")
	if pw == "" {
		t.Skip()
	}
	d := newDevice("127.0.0.1", pw)
	d.full = true
	go d.run()
	for end, asked := time.Now().Add(15*time.Second), false; ; time.Sleep(50 * time.Millisecond) {
		d.mu.Lock()
		s, dark := d.screen, d.dark
		d.mu.Unlock()
		if s.State == lit && !asked {
			asked = d.flipScreen()
		} else if asked && s.Why != "" {
			if s.State != lit || dark {
				t.Error(s, dark)
			}
			t.Log(s.Why)
			return
		}
		if time.Now().After(end) {
			t.Fatal(s, dark)
		}
	}
}
