//go:build !windows

package main

import "net"

func main() {}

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
