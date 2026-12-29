//go:build try

package main

/*
void nrTry(int what, int a, int b, int c, const char *s);
int nrTryPost(void);
char *nrTryWhere(void);
void nrhKey(int code, int on);
void nrhMove(int x, int y);
void nrhButton(int b, int on);
*/
import "C"

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// Only in the copy used for trying things out: a script says what to press, and it happens
// the way it would for a person, through the window.
func init() {
	if f := os.Getenv("NRT_FROM"); f != "" {
		updateFrom = f
	}
	go func() {
		b, err := os.ReadFile(os.Getenv("NRT_SCRIPT"))
		if err != nil {
			return
		}
		os.Chdir(os.Getenv("NRT_AT"))
		time.Sleep(3 * time.Second)
		for _, l := range strings.Split(string(b), "\n") {
			var w, s string
			var x, y, z int
			f := strings.Fields(l)
			if len(f) == 0 {
				continue
			}
			w = f[0]
			do := func(what int) {
				macShell{}.later(func() { lent(func(p []*C.char) { C.nrTry(C.int(what), C.int(x), C.int(y), C.int(z), p[0]) }, s) })
			}
			switch w {
			case "click", "right", "key", "size", "wheel":
				fmt.Sscan(strings.Join(f[1:], " "), &x, &y, &z)
				do(map[string]int{"click": 1, "right": 2, "key": 3, "size": 4, "wheel": 6}[w])
			case "press", "into", "pic": // a button by its name, box number x, or a point in the picture
				at := make(chan bool)
				macShell{}.later(func() {
					n, ok := 0, false
					if w == "pic" {
						fmt.Sscan(strings.Join(f[1:], " "), &x, &y)
					}
					for _, e := range mac.build().Els {
						switch {
						case w == "pic" && e.K == "pic":
							x, y, ok = e.X+e.W*x/100, e.Y+e.H*y/100, true
						case w == "press" && e.ID != 0 && e.K != "field" && strings.HasPrefix(e.T, strings.TrimPrefix(l, "press ")):
							x, y, ok = e.X+min(e.W/2, 60), e.Y+e.H/2, true
						case w == "into" && e.K == "field":
							if n++; fmt.Sprint(n) == f[1] {
								x, y, ok = e.X+e.W/2, e.Y+e.H/2, true
							}
						}
						if ok {
							break
						}
					}
					if !ok {
						fmt.Println("script: NOT THERE:", l)
					}
					at <- ok
				})
				if <-at {
					do(1)
				}
			case "type":
				s = strings.TrimPrefix(l, "type ")
				do(5)
			case "say":
				macShell{}.later(func() {
					fmt.Println("script:", l, "| page", mac.page, "| copied", len(macShell{}.read().clip), macShell{}.read().files, "| big", mac.big != nil, "| front", macShell{}.front())
				})
			case "hold", "let": // real keys, as from a keyboard
				for _, k := range f[1:] {
					fmt.Sscan(k, &x)
					C.nrhKey(C.int(x), C.int(b2i(w == "hold")))
					time.Sleep(80 * time.Millisecond)
				}
			case "move": // the real mouse, in thousandths of the screen
				fmt.Sscan(strings.Join(f[1:], " "), &x, &y)
				C.nrhMove(C.int(x*65535/1000), C.int(y*65535/1000))
			case "tap":
				C.nrhButton(0, 1)
				C.nrhButton(0, 0)
			case "where":
				macShell{}.later(func() {
					fmt.Println("script:", l, taken(C.nrTryWhere()), "bar", mac.bar, "full", mac.full, mac.W, mac.H)
				})
			case "may":
				macShell{}.later(func() {
					l, u := mac.host.may()
					fmt.Println("script: may look", l, "use", u, "post", C.nrTryPost() != 0, "at", time.Now().Format("15:04:05"))
				})
			case "password":
				macShell{}.later(func() { os.WriteFile(f[1], []byte(mac.pw), 0o600) })
			case "copy":
				macShell{}.later(func() { macShell{}.write(clip{clipText: toWide(strings.TrimPrefix(l, "copy "))}) })
			case "wait":
				fmt.Sscan(f[1], &x)
				time.Sleep(time.Duration(x) * time.Millisecond)
			case "shot":
				if err := tool("/usr/sbin/screencapture", "-x", f[1]); err != nil {
					fmt.Println("script:", err)
				}
			}
			time.Sleep(150 * time.Millisecond)
		}
	}()
}
