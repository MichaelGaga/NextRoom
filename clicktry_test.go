//go:build darwin

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Clicks the way Next Room on Windows sends them.
func TestDemoClicks(t *testing.T) {
	f := os.Getenv("NRT_HOST")
	if f == "" {
		t.Skip()
	}
	pw, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	W, _ := strconv.Atoi(os.Getenv("NRT_W"))
	H, _ := strconv.Atoi(os.Getenv("NRT_H"))
	d := newDevice("127.0.0.1", string(pw))
	go d.run()
	defer func() { d.set(func() { d.closed = true }); d.hangUp() }()
	d.view(true)
	time.Sleep(3 * time.Second)
	say := func(s string) {
		time.Sleep(700 * time.Millisecond)
		g, _ := os.OpenFile("shots/target.txt", os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
		g.WriteString("== " + s + "\n")
		g.Close()
	}
	move := func(x, y int) { d.send(cMove, u16((x*65536+32768)/W, (y*65536+32768)/H)) }
	button := func(x, y, b, on int) {
		move(x, y)
		d.send(cButton, []byte{byte(b), byte(on)})
	}
	click := func(x, y, b int) {
		for i := 0; i < 10; i++ {
			move(x-10+i, y)
			time.Sleep(8 * time.Millisecond)
		}
		button(x, y, b, 1)
		move(x, y) // Windows says so by itself
		time.Sleep(70 * time.Millisecond)
		button(x, y, b, 0)
		move(x, y)
	}
	shot := func(n string) { exec.Command("/usr/sbin/screencapture", "-x", "shots/"+n+".png").Run() }
	say("blank")
	click(400, 300, 0)
	say("blank twice, fast")
	click(420, 300, 0)
	click(420, 300, 0)
	say("right")
	click(440, 300, 1)
	say("button")
	click(200, 140, 0)
	say("tick")
	click(135, 195, 0)
	say("menu, press Two")
	click(200, 245, 0)
	time.Sleep(600 * time.Millisecond)
	shot("50-menu")
	click(200, 267, 0)
	say("drag the window by its title")
	button(400, 88, 0, 1)
	for i := 0; i < 40; i++ {
		move(400+i*5, 88+i*3)
		time.Sleep(10 * time.Millisecond)
	}
	button(600, 208, 0, 0)
	time.Sleep(500 * time.Millisecond)
	shot("51-dragged")
	say("the desktop, a folder, double click")
	exec.Command("osascript", "-e", `tell application "Finder" to activate`).Run()
	time.Sleep(time.Second)
	shot("52-finder")
	b0, err := exec.Command("osascript", "-e", `do shell script "mkdir -p ~/Spot/Inside"
tell application "Finder"
	open (path to home folder as text) & "Spot" as alias
	set w to front Finder window
	set bounds of w to {700, 300, 1300, 700}
	set current view of w to icon view
	set position of item "Inside" of target of w to {200, 120}
	delay 1
	return bounds of w
end tell`).CombinedOutput()
	t.Log("finder says", string(b0), err)
	b1, _ := exec.Command("osascript", "-e", `tell application "System Events" to tell process "Finder" to get position of (first UI element of UI element 1 of scroll area 1 of splitter group 1 of front window)`).CombinedOutput()
	t.Log("the icon is at", string(b1))
	shot("52-spot")
	for _, x := range [][2]int{{700 + 200 + 150, 300 + 120 + 52}, {700 + 200, 300 + 120 + 52}} {
		click(x[0], x[1], 0)
		click(x[0], x[1], 0)
		time.Sleep(1200 * time.Millisecond)
		n, _ := exec.Command("osascript", "-e", `tell application "Finder" to get name of front window`).CombinedOutput()
		t.Log("after a double click at", x, "the window is", string(n))
	}
	shot("52-opened")
	say("menu bar: File")
	click(120, 12, 0)
	time.Sleep(700 * time.Millisecond)
	shot("53-file")
	b, _ := os.ReadFile("shots/target.txt")
	t.Log("\n" + string(b))
	d.mu.Lock()
	t.Log("it says:", d.screen.Why, "|", d.why, strings.Join([]string{d.stuck}, ""), d.notes)
	d.mu.Unlock()
}
