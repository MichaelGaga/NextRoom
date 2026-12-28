//go:build try

package main

import (
	"os"
	"strconv"
	"strings"
	"time"
	"unsafe"
)

// Only in the copy used for trying things out: drops files when a script asks for it,
// or puts them on the clipboard.
var breakAgent string // a version that doesn't work, to see the PC go back to the last one

func init() {
	quietFor, agentUpdates.first = 3*time.Second, 6*time.Second
	if breakAgent != "" && len(os.Args) > 1 && os.Args[1] == "--agent" {
		os.Exit(1)
	}
	pretendPads = filePads{}
	listenFlow, listenFlags = 1, 0
	go func() {
		for {
			time.Sleep(200 * time.Millisecond)
			b, err := os.ReadFile(`Z:\tmp\try.txt`)
			if err != nil || win == nil {
				continue
			}
			f := strings.Split(strings.TrimSpace(string(b)), "|")
			os.Remove(`Z:\tmp\try.txt`)
			x, _ := strconv.Atoi(f[0])
			y, _ := strconv.Atoi(f[1])
			d := make([]byte, 20)
			d[0], d[16] = 20, 1
			*(*point)(unsafe.Pointer(&d[4])) = point{int32(x), int32(y)}
			for _, p := range f[2:] {
				d = append(append(d, wideBytes(p)...), 0, 0)
			}
			d = append(d, 0, 0)
			h, _, _ := pGlobalAlloc.Call(0x42, uintptr(len(d)))
			p, _, _ := pGlobalLock.Call(h)
			copy(unsafe.Slice((*byte)(*(*unsafe.Pointer)(unsafe.Pointer(&p))), len(d)), d)
			pGlobalUnlock.Call(h)
			pPostMessage.Call(win.hwnd, 0x233, h, 0)
		}
	}()
	if len(os.Args) > 2 && os.Args[1] == "--copy" { // like copying files in Explorer
		h := owner()
		onClipboard(h, func() error {
			pEmptyClipboard.Call()
			d := make([]byte, 20)
			d[0], d[16] = 20, 1
			for _, p := range os.Args[2:] {
				d = append(append(d, wideBytes(p)...), 0, 0)
			}
			return putClip(15, append(d, 0, 0))
		})
		os.Exit(0)
	}
}

func wideBytes(s string) (b []byte) {
	for _, r := range s {
		b = append(b, byte(r), byte(r>>8))
	}
	return
}

// filePads is a controller whose buttons are typed into a file.
type filePads struct{}

func (filePads) read(i int) (r padReport, ok bool) {
	b, err := os.ReadFile(`Z:\tmp\pad.txt`)
	if i > 0 || err != nil {
		return r, false
	}
	copy(r[:], b)
	return r, true
}
func (filePads) rumble(int, byte, byte) {}
