package main

import (
	"image"
	"math"
	"math/rand"
	"testing"
)

// Working out only what changed must give exactly what working out all of it gives.
func TestGlass(t *testing.T) {
	r := rand.New(rand.NewSource(2))
	for _, s := range [][4]int{{640, 400, 455, 285}, {640, 400, 1001, 626}, {333, 211, 100, 64}, {1920, 1080, 1366, 768}, {64, 64, 63, 1}, {500, 300, 500, 200}} {
		c := canvas{w: s[0], h: s[1], px: make([]byte, s[0]*s[1]*4), news: make([][2]int, (s[1]+square-1)/square)}
		r.Read(c.px)
		var g glass
		g.show(&c, s[2], s[3])
		for k := 0; k < 25; k++ {
			for n := 0; n < 1+k%3; n++ {
				x, y := r.Intn(c.w), r.Intn(c.h)
				b := image.Rect(x, y, min(c.w, x+1+r.Intn(90)), min(c.h, y+1+r.Intn(90)))
				for yy := b.Min.Y; yy < b.Max.Y; yy++ {
					r.Read(c.px[(yy*c.w+b.Min.X)*4 : (yy*c.w+b.Max.X)*4])
				}
				c.touch(b)
			}
			g.show(&c, s[2], s[3])
			var all glass
			all.show(&c, s[2], s[3])
			if string(all.px) != string(g.px) {
				t.Fatal("not the same", s, k)
			}
		}
	}
}

func TestGlassLooksRight(t *testing.T) {
	for _, n := range [][2]int{{1920, 1366}, {1080, 768}, {480, 1400}, {7, 7}, {3, 1}, {1, 5}, {3840, 1000}} {
		for i, s := range spans(n[0], n[1]) {
			sum, mid := uint64(0), 0.0
			for k, p := range s.part {
				if p > 256 {
					t.Fatal("part", n, i, s)
				}
				sum += p
				mid += float64(p) / 256 * (float64(s.from+k) + 0.5)
			}
			want := (float64(i) + 0.5) * float64(n[0]) / float64(n[1])
			if sum != 256 || s.from < 0 || s.from+len(s.part) > n[0] || math.Abs(mid-want) > 0.51 {
				t.Fatal(n, i, s, mid, want)
			}
		}
	}
	for _, v := range []uint32{0, 0xFFFFFFFF, 0x12345678, 0xFF0000FF} {
		if shut4(open4(v)*256) != v || shut4(open4(v)*100+open4(v)*156) != v {
			t.Fatalf("%x", v)
		}
	}
}

func BenchmarkGlassAll(b *testing.B) {
	c := canvas{w: 1920, h: 1080, px: make([]byte, 1920*1080*4), news: make([][2]int, 17)}
	var g glass
	for i := 0; i < b.N; i++ {
		c.touch(image.Rect(0, 0, 1920, 1080))
		g.show(&c, 1366, 768)
	}
}

func BenchmarkGlassTyping(b *testing.B) {
	c := canvas{w: 1920, h: 1080, px: make([]byte, 1920*1080*4), news: make([][2]int, 17)}
	var g glass
	for i := 0; i < b.N; i++ {
		c.touch(image.Rect(256, 512, 320, 576))
		c.touch(image.Rect(1856, 1024, 1920, 1080))
		g.show(&c, 1366, 768)
	}
}
