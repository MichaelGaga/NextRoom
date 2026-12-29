package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	utf "unicode/utf16"
)

// On the way between two PCs a clipboard looks the way Windows has it. These turn it into
// what a Mac has, and back.

func toWide(s string) []byte {
	b := make([]byte, 0, 2*len(s))
	for _, c := range utf.Encode([]rune(s)) {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return b
}

func fromWide(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf.Decode(u))
}

// A Mac ends lines with one character, Windows with two.
func toWindowsLines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
}
func toMacLines(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// toWindowsHTML adds the notes about where everything starts that Windows wants on top.
func toWindowsHTML(s string) []byte {
	const top = "Version:0.9\r\nStartHTML:%010d\r\nEndHTML:%010d\r\nStartFragment:%010d\r\nEndFragment:%010d\r\n"
	const open, shut = "<html><body>\r\n<!--StartFragment-->", "<!--EndFragment-->\r\n</body></html>"
	n := len(fmt.Sprintf(top, 0, 0, 0, 0))
	a := n + len(open)
	return []byte(fmt.Sprintf(top, n, a+len(s)+len(shut), a, a+len(s)) + open + s + shut)
}

func fromWindowsHTML(b []byte) (string, bool) {
	at := func(what string) int {
		n := -1
		if i := bytes.Index(b, []byte(what+":")); i >= 0 && i < 400 {
			fmt.Sscanf(string(b[i+len(what)+1:min(len(b), i+len(what)+12)]), "%d", &n)
		}
		return n
	}
	a, z := at("StartFragment"), at("EndFragment")
	if a <= 0 || z < a || z > len(b) {
		return "", false
	}
	return "<meta charset=\"utf-8\">" + string(b[a:z]), true
}

// readDIB makes a picture out of the way Windows keeps one on its clipboard.
func readDIB(d []byte) (*image.NRGBA, error) {
	if !goodDIB(d) {
		return nil, errPicture
	}
	le := binary.LittleEndian
	head, w, h := int(le.Uint32(d)), int(int32(le.Uint32(d[4:]))), int(int32(le.Uint32(d[8:])))
	bits, comp, used := int(le.Uint16(d[14:])), le.Uint32(d[16:]), int(le.Uint32(d[32:]))
	down := h < 0
	if down {
		h = -h
	}
	masks := [3]uint32{0xFF0000, 0xFF00, 0xFF}
	if bits == 16 {
		masks = [3]uint32{0x7C00, 0x3E0, 0x1F}
	}
	at := head
	if comp == 3 {
		for i := range masks {
			masks[i] = le.Uint32(d[40+4*i:])
		}
		if head == 40 {
			at += 12
		}
	}
	var table []byte
	if bits <= 8 && used == 0 {
		used = 1 << bits
	}
	table = d[at : at+4*used]
	at += 4 * used
	part := func(v, m uint32) byte {
		if m == 0 {
			return 0
		}
		v &= m
		for m&1 == 0 {
			v, m = v>>1, m>>1
		}
		return byte(uint64(v) * 255 / uint64(m))
	}
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	line := (w*bits + 31) / 32 * 4
	for y := 0; y < h; y++ {
		src := d[at+line*(h-1-y):]
		if down {
			src = d[at+line*y:]
		}
		dst := im.Pix[im.Stride*y:]
		for x := 0; x < w; x++ {
			var r, g, b byte
			switch bits {
			case 24:
				b, g, r = src[3*x], src[3*x+1], src[3*x+2]
			case 16, 32:
				v := uint32(le.Uint16(src[x*bits/8:]))
				if bits == 32 {
					v = le.Uint32(src[4*x:])
				}
				r, g, b = part(v, masks[0]), part(v, masks[1]), part(v, masks[2])
			default:
				i := int(src[x*bits/8]>>(8-bits-x*bits%8)) & (1<<bits - 1)
				if 4*i+2 < len(table) {
					b, g, r = table[4*i], table[4*i+1], table[4*i+2]
				}
			}
			dst[4*x], dst[4*x+1], dst[4*x+2], dst[4*x+3] = r, g, b, 255
		}
	}
	return im, nil
}

func writeDIB(im image.Image) []byte {
	r := im.Bounds()
	w, h := r.Dx(), r.Dy()
	d := make([]byte, 40+4*w*h)
	le := binary.LittleEndian
	le.PutUint32(d, 40)
	le.PutUint32(d[4:], uint32(w))
	le.PutUint32(d[8:], uint32(h))
	le.PutUint16(d[12:], 1)
	le.PutUint16(d[14:], 32)
	le.PutUint32(d[20:], uint32(4*w*h))
	for y := 0; y < h; y++ {
		o := 40 + 4*w*(h-1-y)
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(im.At(r.Min.X+x, r.Min.Y+y)).(color.NRGBA)
			a := int(c.A) // over white, like Windows shows it
			over := func(v byte) byte { return byte((int(v)*a + 255*(255-a)) / 255) }
			d[o], d[o+1], d[o+2], d[o+3] = over(c.B), over(c.G), over(c.R), 255
			o += 4
		}
	}
	return d
}

func pngToDIB(b []byte) []byte {
	c, err := png.DecodeConfig(bytes.NewReader(b))
	if err != nil || c.Width*c.Height*4 > fullClip {
		return nil
	}
	im, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return nil
	}
	return writeDIB(im)
}

func dibToPNG(d []byte) []byte {
	im, err := readDIB(d)
	if err != nil {
		return nil
	}
	var b bytes.Buffer
	if (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, im) != nil {
		return nil
	}
	return b.Bytes()
}
