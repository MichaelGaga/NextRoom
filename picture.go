package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/maphash"
	"image"
	"image/jpeg"
	"runtime"
	"sort"
	"sync"

	"github.com/klauspost/compress/zstd"
)

// The picture travels as pieces: 64-pixel squares that changed, joined into short strips.
// Text and plain windows go exactly as they are; photos and video go as JPEG, then get
// sharpened once they hold still. When something scrolls, the other side is told to move
// what it already has.
const (
	square   = 64
	maxRun   = 4 // squares in one strip
	exact    = 0
	photo    = 1
	moved    = 2  // data is an int16: how many lines down the same picture was
	pieceTop = 13 // x,y,w,h uint16, kind, length uint32
)

type piece struct {
	r    image.Rectangle
	kind byte
	data []byte
}

type maker struct {
	w, h, cols, rows int
	have             []byte   // what the other side was last sent
	sums, last       []uint64 // a checksum for every 64-pixel piece of every line, now and before
	seed             maphash.Seed
	soft             []bool  // squares that went as JPEG and could be sharper
	still            []int   // frames since each square changed
	film             []uint8 // how many times running each square went as JPEG
	quality          int
}

func (m *maker) reset() { m.w, m.h = 0, 0 }

func (m *maker) size(w, h int) {
	m.w, m.h = w, h
	m.cols, m.rows = (w+square-1)/square, (h+square-1)/square
	m.have = make([]byte, w*h*4)
	m.sums, m.last, m.seed = make([]uint64, m.cols*h), make([]uint64, m.cols*h), maphash.MakeSeed()
	m.soft = make([]bool, m.cols*m.rows)
	m.still = make([]int, m.cols*m.rows)
	m.film = make([]uint8, m.cols*m.rows)
	if m.quality == 0 {
		m.quality = 65
	}
}

func (m *maker) box(c, r int) image.Rectangle {
	return image.Rect(c*square, r*square, min((c+1)*square, m.w), min((r+1)*square, m.h))
}

// spread runs f for every row of squares, on all the processor's cores.
func spread(n int, f func(int)) {
	k := min(runtime.GOMAXPROCS(0), n)
	if k <= 1 {
		for i := 0; i < n; i++ {
			f(i)
		}
		return
	}
	var wg sync.WaitGroup
	next := make(chan int, n)
	for i := 0; i < n; i++ {
		next <- i
	}
	close(next)
	for i := 0; i < k; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				f(i)
			}
		}()
	}
	wg.Wait()
}

// make compares a new BGRA screen with what was sent and returns the pieces to send.
// sharpen is how many quiet frames a blurry square waits before it's sent again.
func (m *maker) make(px []byte, w, h, sharpen int) []piece {
	fresh := w != m.w || h != m.h
	if fresh {
		m.size(w, h)
	}
	stride := w * 4
	m.sums, m.last = m.last, m.sums
	spread(m.rows, func(r int) {
		for y := r * square; y < min((r+1)*square, h); y++ {
			for c := 0; c < m.cols; c++ {
				m.sums[y*m.cols+c] = maphash.Bytes(m.seed, px[y*stride+c*square*4:y*stride+min((c+1)*square, w)*4])
			}
		}
	})
	var shifts []piece
	if !fresh {
		shifts = m.scroll()
	}
	rows := make([][]piece, m.rows)
	left := make([]int, m.rows) // how much sharpening each row may do, so it never clogs the line
	for i := range left {
		left[i] = 2 * maxRun
	}
	spread(m.rows, func(r int) {
		var run image.Rectangle
		var sharp bool
		flush := func() {
			if !run.Empty() {
				// Something that keeps going as JPEG is a film: don't try the other way each time.
				film := !sharp
				for c := run.Min.X / square; c*square < run.Max.X; c++ {
					film = film && m.film[r*m.cols+c]%16 >= 3
				}
				p := m.pack(run, sharp, film)
				rows[r] = append(rows[r], p)
				for c := run.Min.X / square; c*square < run.Max.X; c++ {
					i := r*m.cols + c
					m.soft[i] = p.kind == photo && !sharp
					if m.soft[i] {
						m.film[i]++
					} else {
						m.film[i] = 0
					}
				}
			}
			run = image.Rectangle{}
		}
		for c := 0; c < m.cols; c++ {
			b, i := m.box(c, r), r*m.cols+c
			diff := fresh
			for y := b.Min.Y; y < b.Max.Y; y++ {
				o := y * stride
				if !diff && m.sums[y*m.cols+c] == m.last[y*m.cols+c] {
					continue
				}
				diff = true
				copy(m.have[o+b.Min.X*4:o+b.Max.X*4], px[o+b.Min.X*4:o+b.Max.X*4])
			}
			again := false
			if diff {
				m.still[i] = 0
			} else if m.still[i]++; m.soft[i] && m.still[i] >= sharpen && left[r] > 0 {
				again = true
				left[r]--
			}
			if !diff && !again {
				flush()
				continue
			}
			if !run.Empty() && (sharp != again || run.Dx() >= maxRun*square) {
				flush()
			}
			sharp = again
			run = run.Union(b)
		}
		flush()
	})
	out := shifts
	for _, r := range rows {
		out = append(out, r...)
	}
	return out
}

// scroll looks for lines that only moved up or down, moves them in what the other side has,
// and returns the moves. last is brought up to date with them.
func (m *maker) scroll() []piece {
	type col struct{ c, n int }
	var busy []col
	for c := 0; c < m.cols; c++ {
		n := 0
		for y := 0; y < m.h; y++ {
			if i := y*m.cols + c; m.sums[i] != m.last[i] {
				n++
			}
		}
		if n >= 48 {
			busy = append(busy, col{c, n})
		}
	}
	if len(busy) == 0 {
		return nil
	}
	sort.Slice(busy, func(i, j int) bool { return busy[i].n > busy[j].n })
	votes := map[int]int{}
	for _, b := range busy[:min(4, len(busy))] {
		at := make(map[uint64]int, m.h)
		for y := 0; y < m.h; y++ {
			k := m.last[y*m.cols+b.c]
			if _, twice := at[k]; twice {
				at[k] = -1 // blank lines and the like say nothing about where they came from
			} else {
				at[k] = y
			}
		}
		for y := 0; y < m.h; y++ {
			i := y*m.cols + b.c
			if m.sums[i] == m.last[i] {
				continue
			}
			if from, ok := at[m.sums[i]]; ok && from >= 0 {
				votes[from-y]++
			}
		}
	}
	dy, best := 0, 23
	for d, n := range votes {
		if d != 0 && (n > best || n == best && d < dy) {
			dy, best = d, n
		}
	}
	if dy == 0 {
		return nil
	}
	var out []piece
	data := u16(dy)
	for _, b := range busy {
		c := b.c
		var runs [][2]int
		start := -1
		lo, hi := max(0, -dy), min(m.h, m.h-dy)
		for y := lo; y <= hi; y++ {
			if y < hi && m.sums[y*m.cols+c] == m.last[(y+dy)*m.cols+c] {
				if start < 0 {
					start = y
				}
				continue
			}
			if start >= 0 && y-start >= 32 {
				runs = append(runs, [2]int{start, y})
			}
			start = -1
		}
		if dy < 0 { // lines move down, so start from the bottom
			for i, j := 0, len(runs)-1; i < j; i, j = i+1, j-1 {
				runs[i], runs[j] = runs[j], runs[i]
			}
		}
		was := make([]bool, m.rows)
		for r := range was {
			was[r] = m.soft[r*m.cols+c]
		}
		for _, run := range runs {
			r := image.Rect(c*square, run[0], min((c+1)*square, m.w), run[1])
			shift(m.have, m.w, r, dy)
			for y := 0; y < r.Dy(); y++ {
				yy := run[0] + y
				if dy < 0 {
					yy = run[1] - 1 - y
				}
				m.last[yy*m.cols+c] = m.last[(yy+dy)*m.cols+c]
				i := yy/square*m.cols + c
				m.still[i] = 0
				if was[(yy+dy)/square] {
					m.soft[i] = true
				}
			}
			out = append(out, piece{r, moved, data})
		}
	}
	return out
}

// shift copies the lines dy below r into r, in the order that never reads a line already written.
func shift(px []byte, w int, r image.Rectangle, dy int) {
	n := r.Dx() * 4
	for i := 0; i < r.Dy(); i++ {
		y := r.Min.Y + i
		if dy < 0 {
			y = r.Max.Y - 1 - i
		}
		to, from := (y*w+r.Min.X)*4, ((y+dy)*w+r.Min.X)*4
		copy(px[to:to+n], px[from:from+n])
	}
}

var zips = sync.Pool{New: func() any {
	z, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1), zstd.WithEncoderCRC(false))
	if err != nil {
		panic(err)
	}
	return z
}}

func (m *maker) pack(r image.Rectangle, sharp, film bool) piece {
	if film {
		if j, err := encode(m.have, m.w, r, m.quality); err == nil {
			return piece{r, photo, j}
		}
	}
	n := r.Dx() * r.Dy()
	raw := make([]byte, 0, n*4)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		o := (y*m.w + r.Min.X) * 4
		raw = append(raw, m.have[o:o+r.Dx()*4]...)
	}
	z := zips.Get().(*zstd.Encoder)
	b := z.EncodeAll(raw, make([]byte, 0, n/2))
	zips.Put(z)
	limit, q := n*2/5, m.quality
	if sharp {
		limit, q = n*3/2, 92
	}
	if len(b) <= limit {
		return piece{r, exact, b}
	}
	j, err := encode(m.have, m.w, r, q)
	if err != nil || len(j) > len(b) {
		return piece{r, exact, b}
	}
	return piece{r, photo, j}
}

// frame puts pieces into one message: number, width, height, count, then each piece.
func frame(id uint32, w, h int, ps []piece) []byte {
	n := 10
	for _, p := range ps {
		n += pieceTop + len(p.data)
	}
	b := make([]byte, 0, n)
	b = binary.BigEndian.AppendUint32(b, id)
	b = append(b, u16(w, h, len(ps))...)
	for _, p := range ps {
		b = append(b, u16(p.r.Min.X, p.r.Min.Y, p.r.Dx(), p.r.Dy())...)
		b = append(b, p.kind)
		b = binary.BigEndian.AppendUint32(b, uint32(len(p.data)))
		b = append(b, p.data...)
	}
	return b
}

type canvas struct {
	w, h int
	px   []byte
	news [][2]int // for each band of squares: which columns changed since they were last shown
}

var unzip, _ = zstd.NewReader(nil, zstd.WithDecoderConcurrency(0), zstd.WithDecoderMaxMemory(64<<20))
var errPicture = errors.New("damaged picture")

// apply draws a frame message and returns its number and the area that changed.
func (c *canvas) apply(b []byte) (uint32, image.Rectangle, error) {
	var all image.Rectangle
	if len(b) < 10 {
		return 0, all, errPicture
	}
	id, w, h, n := binary.BigEndian.Uint32(b), get16(b[4:], 0), get16(b[4:], 1), get16(b[4:], 2)
	if w == 0 || h == 0 || w > 16384 || h > 16384 {
		return id, all, errPicture
	}
	if w != c.w || h != c.h {
		c.w, c.h, c.px = w, h, make([]byte, w*h*4)
		c.news = make([][2]int, (h+square-1)/square)
	}
	ps := make([]piece, 0, n)
	at := 10
	for i := 0; i < n; i++ {
		if len(b) < at+pieceTop {
			return id, all, errPicture
		}
		x, y, pw, ph := get16(b[at:], 0), get16(b[at:], 1), get16(b[at:], 2), get16(b[at:], 3)
		size := int(binary.BigEndian.Uint32(b[at+9:]))
		r := image.Rect(x, y, x+pw, y+ph)
		if size > len(b)-at-pieceTop || pw == 0 || ph == 0 || !r.In(image.Rect(0, 0, w, h)) {
			return id, all, errPicture
		}
		p := piece{r, b[at+8], b[at+pieceTop : at+pieceTop+size]}
		at += pieceTop + size
		all = all.Union(r)
		c.touch(r)
		if p.kind == moved { // these come first and in order
			if size != 2 || len(ps) > 0 {
				return id, all, errPicture
			}
			dy := int(int16(get16(p.data, 0)))
			if y+dy < 0 || y+ph+dy > h {
				return id, all, errPicture
			}
			shift(c.px, w, r, dy)
			continue
		}
		if p.kind > moved || pw > square*maxRun || ph > square {
			return id, all, errPicture
		}
		ps = append(ps, p)
	}
	bad := make([]bool, len(ps))
	spread(len(ps), func(i int) {
		p := ps[i]
		if p.kind == photo {
			bad[i] = c.paste(p.r, p.data) != nil
			return
		}
		raw, err := unzip.DecodeAll(p.data, make([]byte, 0, p.r.Dx()*p.r.Dy()*4))
		if err != nil || len(raw) != p.r.Dx()*p.r.Dy()*4 {
			bad[i] = true
			return
		}
		for y := 0; y < p.r.Dy(); y++ {
			copy(c.px[((p.r.Min.Y+y)*w+p.r.Min.X)*4:], raw[y*p.r.Dx()*4:(y+1)*p.r.Dx()*4])
		}
	})
	for _, x := range bad {
		if x {
			return id, all, errPicture
		}
	}
	return id, all, nil
}

// shrink makes a picture k times smaller, for the mini windows.
func shrink(px []byte, w, h, k int, out []byte) ([]byte, int, int) {
	nw, nh := w/k, h/k
	if len(out) != nw*nh*4 {
		out = make([]byte, nw*nh*4)
	}
	step := max(k/2, 1)
	spread(nh, func(y int) {
		for x := 0; x < nw; x++ {
			var b, g, r, n int
			for yy := 0; yy < k; yy += step {
				o := ((y*k+yy)*w + x*k) * 4
				for xx := 0; xx < k; xx += step {
					b, g, r, n = b+int(px[o+xx*4]), g+int(px[o+xx*4+1]), r+int(px[o+xx*4+2]), n+1
				}
			}
			d := (y*nw + x) * 4
			out[d], out[d+1], out[d+2], out[d+3] = byte(b/n), byte(g/n), byte(r/n), 255
		}
	})
	return out, nw, nh
}

// encode turns a piece of a BGRA screen into a JPEG.
func encode(px []byte, w int, r image.Rectangle, quality int) ([]byte, error) {
	im := image.NewYCbCr(image.Rect(0, 0, r.Dx(), r.Dy()), image.YCbCrSubsampleRatio420)
	for y := 0; y < r.Dy(); y++ {
		s := px[((r.Min.Y+y)*w+r.Min.X)*4:]
		yo := im.Y[y*im.YStride:]
		even := y&1 == 0
		co := y / 2 * im.CStride
		s, yo = s[:r.Dx()*4], yo[:r.Dx()]
		for x := range yo {
			p := s[x*4 : x*4+4 : x*4+4]
			b, g, rr := int32(p[0]), int32(p[1]), int32(p[2])
			yo[x] = uint8((19595*rr + 38470*g + 7471*b + 1<<15) >> 16)
			if even && x&1 == 0 {
				im.Cb[co+x/2] = clamp((-11056*rr - 21712*g + 32768*b + 257<<15) >> 16)
				im.Cr[co+x/2] = clamp((32768*rr - 27440*g - 5328*b + 257<<15) >> 16)
			}
		}
	}
	var out bytes.Buffer
	err := jpeg.Encode(&out, im, &jpeg.Options{Quality: quality})
	return out.Bytes(), err
}

func clamp(v int32) uint8 {
	if uint32(v) > 255 {
		return uint8(^(v >> 31)) // 0 below, 255 above
	}
	return uint8(v)
}

func (c *canvas) paste(r image.Rectangle, data []byte) error {
	im, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return err
	}
	m, ok := im.(*image.YCbCr)
	if !ok || im.Bounds().Dx() != r.Dx() || im.Bounds().Dy() != r.Dy() {
		return errPicture
	}
	if m.SubsampleRatio != image.YCbCrSubsampleRatio420 {
		return errPicture
	}
	n := r.Dx()
	for y := 0; y < r.Dy(); y++ {
		d := c.px[((r.Min.Y+y)*c.w+r.Min.X)*4:][:n*4]
		ys, bs, rs := m.Y[y*m.YStride:][:n], m.Cb[y/2*m.CStride:][:(n+1)/2], m.Cr[y/2*m.CStride:][:(n+1)/2]
		for i := range bs {
			cb, cr := int32(bs[i])-128, int32(rs[i])-128
			red, green, blue := 91881*cr, -22554*cb-46802*cr, 116130*cb
			for x := i * 2; x < min(i*2+2, n); x++ {
				yy := int32(ys[x]) * 0x10101
				o := d[x*4 : x*4+4 : x*4+4]
				o[0], o[1], o[2], o[3] = clamp((yy+blue)>>16), clamp((yy+green)>>16), clamp((yy+red)>>16), 255
			}
		}
	}
	return nil
}
