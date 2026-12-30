package emit_test

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"math/rand/v2"
	"slices"
)

func init() { opsOf["pictures"] = pictureOps }

var (
	pngs  = slices.Concat(goFiles("image/png/testdata/*.png"), goFiles("image/png/testdata/pngsuite/*.png"), goFiles("image/testdata/*.png"))
	gifs  = goFiles("image/testdata/*.gif")
	jpegs = goFiles("image/testdata/*.jpeg", "truncated")
)

var pictureOps = []goOp{
	{"unpng", oneOf(pngs), wantPNG},
	{"unpng?", hurt(pngs), wantPNG},
	{"png", func(r *rand.Rand) ([]byte, []byte) {
		w, h := 1+r.IntN(40), 1+r.IntN(40)
		x := smooth(r, w*h*4)
		if r.IntN(2) == 0 {
			for i := 3; i < len(x); i += 4 {
				x[i] = 255
			}
		}
		return x, []byte{byte(w), byte(h)}
	}, nil},
	{"unjpeg", func(r *rand.Rand) ([]byte, []byte) {
		if r.IntN(2) == 0 {
			return oneOf(jpegs)(r)
		}
		return goJPEG(r), nil
	}, nil},
	{"unjpeg?", hurt(jpegs), nil},
	{"jpeg", func(r *rand.Rand) ([]byte, []byte) {
		w, h := 1+r.IntN(50), 1+r.IntN(50)
		return wavy(r, w, h).Pix, []byte{byte(w), byte(h), byte(1 + r.IntN(100))}
	}, nil},
	{"ungif", func(r *rand.Rand) ([]byte, []byte) {
		if r.IntN(2) == 0 {
			return oneOf(gifs)(r)
		}
		return goGIF(r), nil
	}, wantGIF},
	{"ungif?", hurt(gifs), wantGIF},
	{"gif", func(r *rand.Rand) ([]byte, []byte) {
		w, h, depth := 1+r.IntN(60), 1+r.IntN(60), 1+r.IntN(8)
		x := smooth(r, w*h)
		for i := range x {
			x[i] &= 1<<depth - 1
		}
		return x, []byte{byte(w), byte(depth)}
	}, nil},
}

// smooth are bytes that mostly differ little from the one before.
func smooth(r *rand.Rand, n int) []byte {
	x := make([]byte, n)
	step := 1 + r.IntN(255)
	for i := range x {
		x[i] = byte(r.IntN(step))
		if i > 0 {
			x[i] += x[i-1]
		}
	}
	return x
}

// rgbaOf are the pixels as std gives them: not multiplied by how solid they
// are, eight bits each.
func rgbaOf(m image.Image) []byte {
	b := m.Bounds()
	out := make([]byte, 0, b.Dx()*b.Dy()*4)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			switch c := m.At(x, y).(type) {
			case color.NRGBA64:
				out = append(out, byte(c.R>>8), byte(c.G>>8), byte(c.B>>8), byte(c.A>>8))
			case color.NRGBA:
				out = append(out, c.R, c.G, c.B, c.A)
			default:
				r, g, b, a := c.RGBA()
				out = append(out, byte(r>>8), byte(g>>8), byte(b>>8), byte(a>>8))
			}
		}
	}
	return out
}

func wantPNG(a, _ []byte) ([]byte, bool) {
	m, err := png.Decode(bytes.NewReader(a))
	if err != nil {
		return nil, false
	}
	return fmt.Appendf(rgbaOf(m), "|%d|%d", m.Bounds().Dx(), m.Bounds().Dy()), true
}

func goGIF(r *rand.Rand) []byte {
	g := &gif.GIF{LoopCount: r.IntN(4) - 1}
	for range 1 + r.IntN(3) {
		x, y := r.IntN(5), r.IntN(5)
		pal := make(color.Palette, 1+r.IntN(256))
		for i := range pal {
			pal[i] = color.RGBA{byte(r.Uint32()), byte(i), 3, 255}
		}
		if r.IntN(2) == 0 {
			pal[r.IntN(len(pal))] = color.RGBA{}
		}
		m := image.NewPaletted(image.Rect(x, y, x+1+r.IntN(40), y+1+r.IntN(40)), pal)
		for i := range m.Pix {
			m.Pix[i] = byte(r.IntN(len(pal)))
		}
		// Never 0, or there may be nothing before the frame that says what comes
		// after it: Go then takes what the last one said.
		g.Image, g.Delay, g.Disposal = append(g.Image, m), append(g.Delay, 1+r.IntN(300)), append(g.Disposal, byte(r.IntN(4)))
	}
	g.Config = image.Config{Width: 60, Height: 60}
	var out bytes.Buffer
	if err := gif.EncodeAll(&out, g); err != nil {
		panic(err)
	}
	return out.Bytes()
}

func wantGIF(a, _ []byte) ([]byte, bool) {
	g, err := gif.DecodeAll(bytes.NewReader(a))
	if err != nil {
		return nil, false
	}
	var out []byte
	for i, m := range g.Image {
		for _, p := range m.Pix {
			c := m.Palette[p].(color.RGBA)
			out = append(out, c.R, c.G, c.B, c.A)
		}
		after := map[byte]string{2: "Clear", 3: "Restore"}[g.Disposal[i]]
		if after == "" {
			after = "Keep"
		}
		out = fmt.Appendf(out, "|%d|%d|%d|%d|%d%s", m.Rect.Min.X, m.Rect.Min.Y, m.Rect.Dx(), m.Rect.Dy(), g.Delay[i], after)
	}
	// Go has -1 for once, and otherwise how often it is shown again.
	loops := g.LoopCount + 1
	switch g.LoopCount {
	case -1:
		loops = 1
	case 0:
		loops = 0
	}
	return fmt.Appendf(out, "|%d", loops), true
}

// wavy is a picture as a camera takes them, with few sharp edges.
func wavy(r *rand.Rand, w, h int) *image.RGBA {
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	var f [9]float64
	for i := range f {
		f[i] = r.Float64() * 0.4
	}
	grey := r.IntN(4) == 0
	for y := range h {
		for x := range w {
			var c [3]byte
			for i := range c {
				c[i] = byte(128 + 60*math.Sin(f[i*3]*float64(x)+f[i*3+1]*float64(y)) + 60*math.Cos(f[i*3+2]*float64(x-y)))
			}
			if grey {
				c[1], c[2] = c[0], c[0]
			}
			m.SetRGBA(x, y, color.RGBA{c[0], c[1], c[2], 255})
		}
	}
	return m
}

func goJPEG(r *rand.Rand) []byte {
	var out bytes.Buffer
	if err := jpeg.Encode(&out, wavy(r, 1+r.IntN(80), 1+r.IntN(80)), &jpeg.Options{Quality: 1 + r.IntN(100)}); err != nil {
		panic(err)
	}
	return out.Bytes()
}

// apart says how far two pictures are from each other at the most, and on
// average.
func apart(a, b []byte) (most int, mean float64) {
	sum := 0
	for i := range a {
		d := int(a[i]) - int(b[i])
		most, sum = max(most, d, -d), sum+max(d, -d)
	}
	return most, float64(sum) / float64(len(a))
}

// readJPEG compares pixels with Go's. The transform may round differently by
// one, which a colour can make two or three of.
func readJPEG(got, a, _ []byte) string {
	m, err := jpeg.Decode(bytes.NewReader(a))
	if err != nil {
		return err.Error()
	}
	want := rgbaOf(m)
	size := fmt.Sprintf("|%d|%d", m.Bounds().Dx(), m.Bounds().Dy())
	if len(got) != len(want)+len(size) || string(got[len(want):]) != size {
		return fmt.Sprintf("%d bytes, not %d and %s", len(got), len(want), size)
	}
	if most, mean := apart(got[:len(want)], want); most > 3 || mean > 0.5 {
		return fmt.Sprintf("%d apart, %.2f on average", most, mean)
	}
	return ""
}

func init() {
	readsOf["unjpeg"] = readJPEG
	readsOf["unjpeg?"] = func(got, a, _ []byte) string {
		// The numbers of a damaged file may be too large, and each has its own
		// way to cut them.
		m, err := jpeg.Decode(bytes.NewReader(a))
		if err != nil || len(got) > len(rgbaOf(m)) {
			return ""
		}
		return "too few pixels"
	}
	readsOf["jpeg"] = func(got, a, b []byte) string {
		m, err := jpeg.Decode(bytes.NewReader(got))
		if err != nil {
			return err.Error()
		}
		if m.Bounds() != image.Rect(0, 0, int(b[0]), int(b[1])) {
			return fmt.Sprint("size ", m.Bounds())
		}
		// Not further from the picture than what Go's own writer makes of it.
		src := &image.RGBA{Pix: a, Stride: int(b[0]) * 4, Rect: m.Bounds()}
		var file bytes.Buffer
		if err := jpeg.Encode(&file, src, &jpeg.Options{Quality: int(b[2])}); err != nil {
			return err.Error()
		}
		of, err := jpeg.Decode(&file)
		if err != nil {
			return err.Error()
		}
		_, ours := apart(rgbaOf(m), a)
		if _, theirs := apart(rgbaOf(of), a); ours > theirs*1.1+0.5 {
			return fmt.Sprintf("%.2f from the picture, and Go's %.2f", ours, theirs)
		}
		return ""
	}
	readsOf["png"] = func(got, a, b []byte) string {
		m, err := png.Decode(bytes.NewReader(got))
		if err != nil {
			return err.Error()
		}
		if m.Bounds() != image.Rect(0, 0, int(b[0]), int(b[1])) || !bytes.Equal(rgbaOf(m), a) {
			return "other pixels"
		}
		return ""
	}
	readsOf["gif"] = func(got, a, b []byte) string {
		g, err := gif.DecodeAll(bytes.NewReader(got))
		if err != nil {
			return err.Error()
		}
		if len(g.Image) != 2 || g.LoopCount != 3 || g.Image[1].Rect.Min.X != 1 || g.Delay[0] != 7 || g.Disposal[1] != gif.DisposalPrevious {
			return fmt.Sprintf("%+v", g.Config)
		}
		for i, m := range g.Image {
			if !bytes.Equal(m.Pix, a) {
				return "other pixels"
			}
			if _, _, _, solid := m.Palette[1].RGBA(); (solid == 0) != (i == 1) {
				return "other colours"
			}
		}
		return ""
	}
}
