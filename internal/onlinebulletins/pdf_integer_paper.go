package onlinebulletins

import (
	"bytes"
	"crypto/sha256"
	"image"
	"image/png"
	"io"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"strings"
)

func integerA4(p GeometryPage) bool { return p.Width == 595 && p.Height == 842 }

// Old integer-point exports paint backgrounds with thousands of repeats
// of two monochrome screens. Verify the exact pixels, not just the size.
// The original placement is visible in the page raster, masked as usual.
// No tile is an independently selectable illustration.
type screenEvidence struct {
	dir   string
	known map[[32]byte]bool
}

func (s *screenEvidence) verify(name string) bool {
	if filepath.IsAbs(name) {
		name = strings.TrimPrefix(name, s.dir+string(os.PathSeparator))
	}
	if name == "" || name != filepath.Base(name) || !strings.HasSuffix(name, ".png") {
		return false
	}
	f, err := os.Open(filepath.Join(s.dir, name))
	if err != nil {
		return false
	}
	b, err := io.ReadAll(io.LimitReader(f, 129))
	f.Close()
	if err != nil || len(b) > 128 {
		return false
	}
	sum := sha256.Sum256(b)
	if s.known[sum] {
		return true
	}
	if len(s.known) >= 64 || !screenPNG(b) {
		return false
	}
	if s.known == nil {
		s.known = make(map[[32]byte]bool)
	}
	s.known[sum] = true
	return true
}
func screenPNG(b []byte) bool {
	if len(b) < 26 || len(b) > 128 || b[24] != 1 || b[25] != 0 {
		return false
	}
	cfg, e := png.DecodeConfig(bytes.NewReader(b))
	if e != nil || cfg.Width != 16 || cfg.Height != 16 {
		return false
	}
	img, e := png.Decode(bytes.NewReader(b))
	g, ok := img.(*image.Gray)
	if e != nil || !ok {
		return false
	}
	// Each 8x8 quadrant must repeat exactly, up to a single global
	// translation and inversion of one of the two measured screens.
	var cell [8]byte
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			v := g.GrayAt(x, y).Y
			if v != g.GrayAt(x%8, y%8).Y {
				return false
			}
			if x < 8 && y < 8 {
				cell[y] = cell[y]<<1 | (v >> 7)
			}
		}
	}
	for dx := 0; dx < 8; dx++ {
		for dy := 0; dy < 8; dy++ {
			var code uint64
			for y := 0; y < 8; y++ {
				code = code<<8 | uint64(bits.RotateLeft8(cell[(y+dy)%8], dx))
			}
			switch code {
			case 0x0011005500150055, ^uint64(0x0011005500150055), 0x55aa55aa55aa55aa:
				return true
			}
		}
	}
	return false
}

// The 12pt vertical masthead appears as two tracked strings or four
// quarter-point overprints. Keep the source runs including all overprints.
func integerSidebar(p GeometryPage) map[GeometryText]Box {
	if p.Number < 4 || !historicalA4(p) {
		return nil
	}
	var a []GeometryText
	for _, t := range p.Texts {
		if t.Box.Width <= 0 {
			if len(a) >= 57 || t.FontSize != 12 {
				return nil
			}
			a = append(a, t)
		}
	}
	if len(a) < 2 {
		return nil
	}
	out := map[GeometryText]Box{}
	x0, y0 := a[0].Box.X*p.Width, a[0].Box.Y*p.Height
	// Three exports raise both columns by exactly 9pt. The XML top of
	// the second column is then negative, but the ink is on the page.
	raised := len(a) == 2 && p.Width == 595.22 && p.Height == 842 && math.Abs(x0-47.8294) < .001 && math.Abs(y0-21.8491) < .001
	if !raised && !(x0 >= 39 && x0 <= 58 && y0 >= 23 && y0 <= 117) {
		return nil
	}
	if len(a) == 2 {
		for i, t := range a {
			b := t.Box
			if t.Text != [2]string{"家教會週報", "一看再看、百看不厭"}[i] || !strings.HasSuffix(t.FontFamily, "DFGirl-W5-HK-BF") ||
				math.Abs(b.Width*p.Width+[2]float64{.228, .2268}[i]) > .0001 || math.Abs(b.Height*p.Height-11.988) > .001 ||
				math.Abs(b.X*p.Width-x0+15*float64(i)) > .001 || math.Abs(b.Y*p.Height-y0+23.58*float64(i)) > .001 {
				return nil
			}
			b.X -= 6 / p.Width
			b.Y += 10.5 / p.Height
			b.Width = 12 / p.Width
			b.Height = (12 + 11.77*float64(len([]rune(t.Text))-1)) / p.Height
			if !validBox(b) {
				return nil
			}
			out[t] = b
		}
		return out
	}
	if !integerA4(p) || (len(a) != 53 && len(a) != 56 && len(a) != 57) {
		return nil
	}
	tagline := "一看再看、百看不厭"
	if len(a) == 57 {
		tagline += "的"
	}
	// The two shorter spacings are observed only beside the punctuation.
	d := y0 - a[20].Box.Y*p.Height
	if math.Abs(x0-a[20].Box.X*p.Width-15) > .15 {
		return nil
	}
	var tighten float64
	switch {
	case len(a) != 57 && math.Abs(d-23.52) < .01, len(a) == 57 && math.Abs(d-29.46) < .07:
	case len(a) == 57 && math.Abs(d-28.2) < .01:
		tighten = 1.2
	case len(a) == 57 && math.Abs(d-26.88) < .01:
		tighten = 2.52
	default:
		return nil
	}
	if !matchIntegerColumn(p, a[:20], "家教會週報", 0, out) || !matchIntegerColumn(p, a[20:], tagline, tighten, out) || len(out) != len(a) {
		return nil
	}
	return out
}

func matchIntegerColumn(p GeometryPage, runs []GeometryText, label string, tighten float64, out map[GeometryText]Box) bool {
	x, y := runs[0].Box.X*p.Width, runs[0].Box.Y*p.Height
	for i, r := range []rune(label) {
		offset := 11.78 * float64(i)
		if i == 4 {
			offset -= tighten
		}
		if i > 4 {
			offset -= 2 * tighten
		}
		mask := 0
		for _, t := range runs {
			b := t.Box
			dy := b.Y*p.Height - y - offset
			if math.Abs(dy) > 1 {
				continue
			}
			dx := b.X*p.Width - x
			bit := 1
			if dx < -.1 {
				dx += .24
				bit <<= 1
			}
			if dy > .12 {
				dy -= .24
				bit <<= 2
			}
			height := 11.04
			if t.Text == "、、、、" && r == '、' {
				bit = 15
				height = 11.28
			} else if t.Text != string(r) {
				return false
			}
			if b.Width != 0 || math.Abs(dx) > .002 || math.Abs(dy) > .09 || math.Abs(b.Height*p.Height-height) > .002 || mask&bit != 0 {
				return false
			}
			mask |= bit
			// Measured XML origin relative to the visible 12pt vertical cell.
			b.X -= 6 / p.Width
			b.Y += 9.1 / p.Height
			b.Width = 12 / p.Width
			b.Height = 12 / p.Height
			if !validBox(b) {
				return false
			}
			out[t] = b
		}
		if mask != 15 {
			return false
		}
	}
	return true
}
