//go:build !windows

package main

import "testing"

// The numbers mac_darwin.m has to know.
func TestMacNumbers(t *testing.T) {
	if bAtLogin != 127 || bQuit != 131 || bBig != 132 {
		t.Fatal(bAtLogin, bQuit, bBig)
	}
}
