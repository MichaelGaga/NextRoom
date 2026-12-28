package main

import "image"

// glass is a PC's picture at the size it's shown here. It keeps what it worked out, so when
// something changes only that part is worked out again, on all the processor's cores.
type glass struct {
	w, h, sw, sh int
	xs, ys       []span
	mid          []uint32 // every line of the picture, already at the right width
	px           []byte
}

// span says which pixels make one new pixel, and how much of each (they add up to 256).
type span struct {
	from int
	part []uint64
}

// spans shares n pixels out over m. Smaller: each new pixel is the average of what it covers.
// Larger: it sits between its two nearest ones.
func spans(n, m int) []span {
	out := make([]span, m)
	for i := range out {
		var from int
		var ws []float64
		if m < n {
			a, b := float64(i)*float64(n)/float64(m), float64(i+1)*float64(n)/float64(m)
			from = int(a)
			for p := from; p < n && float64(p) < b-1e-9; p++ {
				ws = append(ws, min(b, float64(p+1))-max(a, float64(p)))
			}
		} else {
			c := min(max((float64(i)+0.5)*float64(n)/float64(m)-0.5, 0), float64(n-1))
			from = int(c)
			ws = []float64{1 - (c - float64(from)), c - float64(from)}
			if from == n-1 {
				ws = ws[:1]
			}
		}
		sum := 0.0
		for _, w := range ws {
			sum += w
		}
		s := span{from: from, part: make([]uint64, len(ws))}
		left, big := 256, 0
		for k, w := range ws {
			v := int(w/sum*256 + 0.5)
			s.part[k] = uint64(v)
			left -= v
			if s.part[k] > s.part[big] {
				big = k
			}
		}
		s.part[big] = uint64(int(s.part[big]) + left)
		out[i] = s
	}
	return out
}

// open and shut move a pixel's four bytes into four wider lanes and back, so one
// multiplication does all of them.
func open4(p uint32) uint64 {
	x := uint64(p)
	x = (x | x<<16) & 0x0000FFFF0000FFFF
	return (x | x<<8) & 0x00FF00FF00FF00FF
}

func shut4(x uint64) uint32 {
	x = (x + 0x0080008000800080) >> 8 & 0x00FF00FF00FF00FF
	x = (x | x>>8) & 0x0000FFFF0000FFFF
	return uint32(x | x>>16)
}

func le32(b []byte) uint32 {
	_ = b[3]
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

// show brings the glass up to date with a picture, at w by h.
func (g *glass) show(c *canvas, w, h int) {
	fresh := g.w != w || g.h != h || g.sw != c.w || g.sh != c.h
	if fresh {
		*g = glass{w: w, h: h, sw: c.w, sh: c.h, xs: spans(c.w, w), ys: spans(c.h, h), mid: make([]uint32, w*c.h), px: make([]byte, w*h*4)}
		for i := range c.news {
			c.news[i] = [2]int{0, c.w}
		}
	}
	// Which new columns each band of the picture touches.
	cols := make([][2]int, len(c.news))
	for i, n := range c.news {
		if n[0] < n[1] {
			cols[i] = [2]int{max(n[0]*w/c.w-2, 0), min((n[1]*w+c.w-1)/c.w+2, w)}
		}
		c.news[i] = [2]int{}
	}
	spread(len(cols), func(b int) {
		x0, x1 := cols[b][0], cols[b][1]
		if x0 == x1 {
			return
		}
		for y := b * square; y < min((b+1)*square, c.h); y++ {
			from, to := c.px[y*c.w*4:(y+1)*c.w*4], g.mid[y*w:(y+1)*w]
			for x := x0; x < x1; x++ {
				s := &g.xs[x]
				var sum uint64
				p := from[s.from*4:]
				for k, part := range s.part {
					sum += open4(le32(p[k*4:])) * part
				}
				to[x] = shut4(sum)
			}
		}
	})
	const lines = 32
	spread((h+lines-1)/lines, func(b int) {
		sum := make([]uint64, w)
		for y := b * lines; y < min((b+1)*lines, h); y++ {
			s := &g.ys[y]
			x0, x1 := w, 0
			for i := s.from / square; i <= (s.from+len(s.part)-1)/square; i++ {
				if cols[i][0] < cols[i][1] {
					x0, x1 = min(x0, cols[i][0]), max(x1, cols[i][1])
				}
			}
			if x0 >= x1 {
				continue
			}
			acc := sum[x0:x1]
			clear(acc)
			for k, part := range s.part {
				from := g.mid[(s.from+k)*w+x0:][:len(acc)]
				for x, p := range from {
					acc[x] += open4(p) * part
				}
			}
			to := g.px[(y*w+x0)*4:][:len(acc)*4]
			for x, v := range acc {
				p := shut4(v)
				o := to[x*4 : x*4+4 : x*4+4]
				o[0], o[1], o[2], o[3] = byte(p), byte(p>>8), byte(p>>16), byte(p>>24)
			}
		}
	})
}

// touch notes that part of the picture is new, for the next glass that shows it.
func (c *canvas) touch(r image.Rectangle) {
	for i := r.Min.Y / square; i*square < r.Max.Y; i++ {
		if n := &c.news[i]; n[0] >= n[1] {
			*n = [2]int{r.Min.X, r.Max.X}
		} else {
			n[0], n[1] = min(n[0], r.Min.X), max(n[1], r.Max.X)
		}
	}
}
