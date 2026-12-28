package main

import "net"

// extra is only set when trying the app where it can't list its own addresses.
var extra string

// addresses lists this PC's own addresses on home networks, the likeliest one first.
func addresses() []string {
	var out []string
	if extra != "" {
		out = append(out, extra)
	}
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		as, _ := i.Addrs()
		for _, a := range as {
			if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsPrivate() {
				out = append(out, n.IP.String())
			}
		}
	}
	// The address this PC would use to go online is the one the other PC can reach.
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil { // sends nothing
		best := hostOf(c.LocalAddr())
		c.Close()
		if ip := net.ParseIP(best); len(out) == 0 && ip != nil && ip.IsPrivate() {
			out = append(out, best)
		}
		for i, a := range out {
			if a == best {
				out[0], out[i] = out[i], out[0]
			}
		}
	}
	return out
}

func abs(a int) int {
	if a < 0 {
		return -a
	}
	return a
}
