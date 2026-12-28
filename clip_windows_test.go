package main

import (
	"bytes"
	"encoding/binary"
	"runtime"
	"testing"
)

// The real Windows clipboard, there and back.
func TestRealClipboard(t *testing.T) {
	runtime.LockOSThread()
	h := owner()
	dib := make([]byte, 40+300*200*4)
	le := binary.LittleEndian
	le.PutUint32(dib, 40)
	le.PutUint32(dib[4:], 300)
	le.PutUint32(dib[8:], 200)
	le.PutUint16(dib[12:], 1)
	le.PutUint16(dib[14:], 32)
	for i := 40; i < len(dib); i++ {
		dib[i] = byte(i * 7)
	}
	b, _ := clip{clipDIB: dib}.pack()
	c, err := unpackClip(b)
	if err != nil || writeClipboard(h, c) != nil {
		t.Fatal(err)
	}
	if !hasClip(2) || !hasClip(17) { // Windows offers it as BITMAP and DIBV5 too
		t.Error("other programs can't use the picture")
	}
	got, err := readClipboard(h)
	if err != nil || !got.shared || !bytes.HasPrefix(got.clip[clipDIB], dib) {
		t.Fatal(err, got.shared, len(got.clip[clipDIB]), len(dib))
	}
	// Copied by another program, as a bitmap.
	scr, _, _ := pGetDC.Call(0)
	bmp, _, _ := pCompatibleBitmap.Call(scr, 120, 80)
	onClipboard(h, func() error { pEmptyClipboard.Call(); pSetClipboardData.Call(2, bmp); return nil })
	got, err = readClipboard(h)
	if err != nil || got.shared || !goodDIB(got.clip[clipDIB]) {
		t.Fatal("a copied bitmap doesn't travel:", err, len(got.clip[clipDIB]))
	}
	writeClipboard(h, clip{clipText: []byte("h\x00i\x00"), clipHTML: []byte("<b>hi</b>")})
	got, _ = readClipboard(h)
	if string(got.clip[clipText]) != "h\x00i\x00" || !bytes.HasPrefix(got.clip[clipHTML], []byte("<b>hi</b>")) || got.secret {
		t.Fatal(got)
	}
	onClipboard(h, func() error {
		pEmptyClipboard.Call()
		putClip(13, []byte("x\x00\x00\x00"))
		return putClip(clipFormat("ExcludeClipboardContentFromMonitorProcessing"), []byte{1})
	})
	if got, _ = readClipboard(h); !got.secret {
		t.Fatal("a password manager's copy isn't left alone")
	}
}
