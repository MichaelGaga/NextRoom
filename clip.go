package main

import (
	"encoding/binary"
	"errors"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// clip is what's on a clipboard, apart from files: the kinds listed here and no others.
type clip map[string][]byte

const (
	clipText = "text" // UTF-16
	clipHTML = "HTML Format"
	clipDIB  = "picture"
	maxClip  = 12 << 20 // on the way
	fullClip = 96 << 20 // unpacked: a 4K screenshot is 33 MB
)

var errClip = errors.New("bad clipboard")
var errBigClip = errors.New("too big for the clipboard")

var clipZip = sync.OnceValue(func() *zstd.Encoder {
	z, _ := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	return z
})
var clipUnzip = sync.OnceValue(func() *zstd.Decoder {
	z, _ := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(fullClip+1024))
	return z
})

func (c clip) pack() ([]byte, error) {
	n := 0
	for _, d := range c {
		n += len(d)
	}
	if n > fullClip {
		return nil, errBigClip
	}
	raw := make([]byte, 0, n+64)
	for _, k := range []string{clipText, clipHTML, clipDIB} {
		if d := c[k]; len(d) > 0 {
			raw = append(raw, byte(len(k)))
			raw = append(raw, k...)
			raw = binary.BigEndian.AppendUint32(raw, uint32(len(d)))
			raw = append(raw, d...)
		}
	}
	b := clipZip().EncodeAll(raw, nil)
	if len(b) > maxClip {
		return nil, errBigClip
	}
	return b, nil
}

func unpackClip(b []byte) (clip, error) {
	raw, err := clipUnzip().DecodeAll(b, nil)
	if err != nil {
		return nil, errClip
	}
	c := clip{}
	for len(raw) > 0 {
		n := int(raw[0])
		if len(raw) < 1+n+4 {
			return nil, errClip
		}
		k := string(raw[1 : 1+n])
		size := int(binary.BigEndian.Uint32(raw[1+n:]))
		raw = raw[5+n:]
		if size > len(raw) {
			return nil, errClip
		}
		d := raw[:size]
		raw = raw[size:]
		switch k {
		case clipText:
			if len(d)%2 != 0 {
				return nil, errClip
			}
		case clipHTML:
		case clipDIB:
			if !goodDIB(d) {
				return nil, errClip
			}
		default:
			continue
		}
		c[k] = d
	}
	return c, nil
}

// goodDIB checks that a picture is as big as it says, so no program here trips over it.
func goodDIB(d []byte) bool {
	if len(d) < 40 {
		return false
	}
	le := binary.LittleEndian
	head, w, h := int64(le.Uint32(d)), int64(int32(le.Uint32(d[4:]))), int64(int32(le.Uint32(d[8:])))
	bits, comp, used := int64(le.Uint16(d[14:])), le.Uint32(d[16:]), int64(le.Uint32(d[32:]))
	if h < 0 {
		h = -h
	}
	if head != 40 && head != 108 && head != 124 || w < 1 || h < 1 || w > 1<<16 || h > 1<<16 || used > 256 {
		return false
	}
	switch bits {
	case 1, 4, 8:
		if used == 0 {
			used = 1 << bits
		}
	case 16, 24, 32:
	default:
		return false
	}
	if comp == 3 && head == 40 { // three colour masks follow
		used += 3
	} else if comp != 0 && comp != 3 {
		return false
	}
	return head+used*4+(w*bits+31)/32*4*h <= int64(len(d))
}
