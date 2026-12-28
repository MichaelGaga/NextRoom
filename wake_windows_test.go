package main

import (
	"net"
	"testing"
)

func TestRealWake(t *testing.T) {
	t.Log(net.Interfaces())
	for _, r := range routes() {
		t.Log(r, shout(r.from, r.to, 9, magic("02:00:00:00:00:12")))
	}
	for _, c := range cards() {
		t.Log(c, shout(c.ips[0], "255.255.255.255", 9, magic("02:00:00:00:00:13")))
	}
	t.Log(cards())
	t.Log(canSleep())
}
