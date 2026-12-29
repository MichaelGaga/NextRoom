package main

import (
	"fmt"
	"image"
	"image/color"
	"strings"
	"testing"
)

func TestMacClipboard(t *testing.T) {
	for _, s := range []string{"", "a", "naïve 😀\r\nline"} {
		if fromWide(toWide(s)) != s {
			t.Error(s)
		}
	}
	if s := toWindowsLines("a\nb\r\nc"); s != "a\r\nb\r\nc" || toMacLines(s) != "a\nb\nc" {
		t.Error(s)
	}
	h := toWindowsHTML("<b>é</b>")
	if s, ok := fromWindowsHTML(h); !ok || !strings.HasSuffix(s, "<b>é</b>") {
		t.Errorf("%q", s)
	}
	for _, bad := range []string{"", "StartFragment:9999999999\r\nEndFragment:3", "<b>"} {
		if _, ok := fromWindowsHTML([]byte(bad)); ok {
			t.Error(bad)
		}
	}
	im := image.NewNRGBA(image.Rect(0, 0, 5, 3))
	for i := range im.Pix {
		im.Pix[i] = byte(i*37) | byte(i%4/3*255)
	}
	d := writeDIB(im)
	if !goodDIB(d) {
		t.Fatal("not a picture Windows would take")
	}
	d = pngToDIB(dibToPNG(d))
	back, err := readDIB(d)
	if err != nil || back.Bounds() != im.Bounds() {
		t.Fatal(err)
	}
	for i := range im.Pix {
		if back.Pix[i] != im.Pix[i] {
			t.Fatal("changed at", i)
		}
	}
	if c := color.NRGBAModel.Convert(back.At(4, 2)); c != im.At(4, 2) {
		t.Error("upside down", c)
	}
	// 1, 8, 16 and 24 bits, two pixels wide: black or red, then white.
	head := func(bits, used byte) []byte {
		d := make([]byte, 40)
		d[0], d[4], d[8], d[12], d[14], d[32] = 40, 2, 1, 1, bits, used
		return d
	}
	table := []byte{0, 0, 255, 0, 255, 255, 255, 0}
	for _, d := range [][]byte{
		append(append(head(1, 2), table...), 0x40, 0, 0, 0),
		append(append(head(8, 2), table...), 0, 1, 0, 0),
		append(head(16, 0), 0, 0x7C, 0xFF, 0x7F),
		append(head(24, 0), 0, 0, 255, 255, 255, 255, 0, 0),
	} {
		im, err := readDIB(d)
		if err != nil || im.NRGBAAt(0, 0) != (color.NRGBA{255, 0, 0, 255}) || im.NRGBAAt(1, 0) != (color.NRGBA{255, 255, 255, 255}) {
			t.Error(d[14], err, im)
		}
	}
	if pngToDIB([]byte("no")) != nil || dibToPNG([]byte("no")) != nil {
		t.Error("made something out of nothing")
	}
}

func TestMacKeys(t *testing.T) {
	seen := map[winKey]int{}
	for c, k := range macKeys {
		if k.vk < 1 || k.vk > 254 || k.scan < 1 || k.scan > 0x7F {
			t.Error(c, k)
		}
		if o, ok := seen[k]; ok && !(c+o == 55+59 || c+o == 24+81) {
			t.Error("twice", c, o)
		}
		seen[k] = c
	}
	for i, vk := range []int{'A', 'S', 'D'} {
		if macKeys[i].vk != vk {
			t.Error(i)
		}
	}
}

func TestSwitcher(t *testing.T) {
	var s switcher
	got := ""
	for _, k := range [][2]int{{58, 1}, {48, 1}, {48, 0}, {58, 1}, {56, 1}, {48, 1}, {48, 0}, {56, 0}, {58, 0}, {48, 1}, {48, 0}, {58, 1}, {0, 1}, {0, 0}, {58, 0}} {
		for _, p := range s.key(k[0], k[1] == 1) {
			got += fmt.Sprint(p)
		}
	}
	if want := "[58 1][58 0][55 1][48 1][48 0][56 1][48 1][48 0][56 0][55 0][48 1][48 0][58 1][0 1][0 0][58 0]"; got != want {
		t.Error(got)
	}
}
