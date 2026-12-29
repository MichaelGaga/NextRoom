//go:build !windows

package main

import (
	"encoding/base64"
	"net"
)

// A Mac has no way to lock a password to one person that an app without a paid Apple
// certificate can use hands-off. The file is one only this person can open instead.
func scramble(s string) (string, error) { return base64.StdEncoding.EncodeToString([]byte(s)), nil }

func unscramble(s string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) == 0 {
		return "", errPicture
	}
	return string(b), nil
}

// shout sends one packet to everyone on a network.
func shout(from, to string, port int, b []byte) error {
	c, err := net.ListenPacket("udp4", net.JoinHostPort(from, "0"))
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.WriteTo(b, &net.UDPAddr{IP: net.ParseIP(to), Port: port})
	return err
}
