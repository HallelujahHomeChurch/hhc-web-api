package onlinebulletins

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const appendixMargin = 760

// Some older originals dedicate their entire last sheet to the restricted
// service roster. A preceding vertical title is only a candidate. Require
// both complete columns, hymns, announcements, prayers and the roster grid.
func appendixSidebar(p GeometryPage) map[GeometryText]Box {
	if p.Number < 4 || !historicalA4(p) {
		return nil
	}
	var runs []GeometryText
	for _, t := range p.Texts {
		if t.Box.Width <= 0 {
			if len(runs) >= 57 || t.FontSize != 12 {
				return nil
			}
			runs = append(runs, t)
		}
	}
	if len(runs) < 2 {
		return nil
	}
	x, y := runs[0].Box.X*p.Width, runs[0].Box.Y*p.Height
	if !(x >= 39 && x <= 50 && y >= 36 && y <= 150) {
		return nil
	}
	out := map[GeometryText]Box{}
	if integerA4(p) {
		if len(runs) != 57 {
			return nil
		}
		dx, dy := x-runs[20].Box.X*p.Width, y-runs[20].Box.Y*p.Height
		if math.Abs(dx-15) > .25 || math.Abs(dy-29.4) > .01 {
			return nil
		}
		if !matchIntegerColumn(p, runs[:20], "家教會週報", 0, out) || !matchIntegerColumn(p, runs[20:], "一看再看、百看不厭的", 0, out) || len(out) != len(runs) {
			return nil
		}
		return out
	}
	labels := []string{"家教會週報", "一看再看、百看不厭的"}
	offsets := []float64{0, -29.4}
	if len(runs) == 5 {
		labels = []string{"家教會週報", "一看再看", "、", "百", "看不厭的"}
		offsets = []float64{0, -28.2, 17.605, 28.105, 39.925}
	}
	if len(labels) != len(runs) {
		return nil
	}
	for i, t := range runs {
		b := t.Box
		dx, width := 0., -.228
		if i != 0 {
			dx = 14.91
			if len(runs) == 5 {
				width = -.232
			}
		}
		if t.Text != labels[i] || !strings.HasSuffix(t.FontFamily, "DFGirl-W5-HK-BF") || math.Abs(b.Width*p.Width-width) > .001 || math.Abs(b.Height*p.Height-11.988) > .001 || math.Abs(x-b.X*p.Width-dx) > .031 || math.Abs(b.Y*p.Height-y-offsets[i]) > .002 {
			return nil
		}
		b.X -= 6 / p.Width
		b.Y += 10.5 / p.Height
		b.Width = 12 / p.Width
		b.Height = (12 + 11.77*float64(utf8.RuneCountInString(t.Text)-1)) / p.Height
		if !validBox(b) {
			return nil
		}
		out[t] = b
	}
	return out
}

func appendixLayout(pages []GeometryPage) bool {
	n := len(pages)
	if n < 5 {
		return false
	}
	for i, p := range pages {
		if p.Number != i+1 {
			return false
		}
	}
	back, last := pages[n-2], pages[n-1]
	if !back.appendixTitle || !historicalA4(back) || back.Width != last.Width || back.Height != last.Height || len(last.Images) != 0 || len(last.Texts) < 110 || len(last.Texts) > 320 {
		return false
	}
	var hymns, announce, prayers bool
	for i, p := range pages[:n-1] {
		for _, t := range p.Texts {
			label := strings.Join(strings.Fields(t.Text), "")
			if strings.Contains(label, "服事表") || strings.Contains(label, "服侍表") {
				return false
			}
			if i == n-3 && label == "小組詩歌" {
				hymns = true
			}
			if i != n-2 {
				continue
			}
			b := t.Box
			x, y := b.X*p.Width, b.Y*p.Height
			if !validBox(b) || y+b.Height*p.Height > 745 {
				return false
			}
			if label == "教會公佈欄" && x >= 250 && x <= 290 && y >= 100 && y <= 310 {
				announce = true
			}
			if label == "得勝與代求" && x >= 15 && x <= 40 && y >= 320 && y <= 565 {
				prayers = true
			}
		}
	}
	if !hymns || !announce || !prayers {
		return false
	}
	for _, img := range back.Images {
		if !validBox(img.Box) || (img.Box.Y+img.Box.Height)*back.Height > 745 {
			return false
		}
	}
	var title, service, date, message Box
	var count int
	var offering bool
	for _, t := range last.Texts {
		label := strings.Join(strings.Fields(t.Text), "")
		b := t.Box
		if !validBox(b) || utf8.RuneCountInString(label) > 22 || (b.Y+b.Height)*last.Height > 420 {
			return false
		}
		if strings.Contains(label, "教會公佈欄") || strings.Contains(label, "代求") || strings.Contains(label, "小組詩歌") {
			return false
		}
		if strings.Contains(label, "奉獻") {
			offering = true
		}
		if utf8.RuneCountInString(label) <= 4 {
			count++
		}
		var dst *Box
		switch label {
		case "主日敬拜服事表":
			dst = &title
		case "服事":
			dst = &service
		case "日期":
			dst = &date
		case "信息":
			dst = &message
		default:
			if strings.Contains(label, "服事表") {
				return false
			}
			continue
		}
		if dst.Width > 0 {
			return false
		}
		*dst = Box{X: b.X * last.Width, Y: b.Y * last.Height, Width: b.Width * last.Width, Height: b.Height * last.Height}
	}
	if !offering || count < 24 || title.Y < 24 || title.Y > 125 {
		return false
	}
	for _, t := range last.Texts {
		if t.Box.Y*last.Height < title.Y-1.3 {
			return false
		}
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < .015 }
	if !near(date.Y-service.Y, 18) || !near(service.X, date.X) || message.X < 100 || message.X > 110 {
		return false
	}
	gap := service.Y - title.Y
	if integerA4(last) {
		standard := (near(title.X, 158.4) || near(title.X, 162.84)) && near(title.Width, 87.367) && near(title.Height, 11.831)
		// A small subset has an alternate centered heading or a taller font.
		centered := near(title.X, 145.92) && near(title.Width, 87.487) && near(title.Height, 11.831) && near(gap, 15.875)
		tall := near(title.X, 158.4) && near(title.Width, 87.367) && near(title.Height, 11.981) && near(gap, 15.875)
		return (standard || centered || tall) &&
			near(date.X, 23.04) && near(date.Width, 16.103) && near(service.Width, 58.085) &&
			near(service.Height, 10.481) && near(date.Height, 10.481) && gap >= 15.86 && gap <= 16.98 &&
			near(message.Width, 30.366) && near(message.Height, 14.381) && near(message.Y-service.Y, 1.59)
	}
	center := near(title.X, 145.92) && near(gap, 17.4)
	return (near(title.X, 158.46) || near(title.X, 162.96) || center) && near(title.Width, 87.412) && near(title.Height, 12.468) &&
		near(date.X, 23.1) && near(date.Width, 15.96) && near(service.Width, 58.074) &&
		near(service.Height, 7.972) && near(date.Height, 7.972) && gap >= 17.33 && gap <= 18.37 &&
		near(message.Width, 30.338) && near(message.Height, 10.969) && near(message.Y-service.Y, 2.16)
}

// Check both physical margins against Poppler's rendered pixels. The
// verification rasters never enter the callback, model inputs or catalog.
func checkAppendixInk(pages []GeometryPage, renderer, absolute, dir string, run func(string, ...string) ([]byte, error)) bool {
	if len(pages) < 5 {
		return false
	}
	for i, edge := range []int{appendixMargin, 420} {
		p := pages[len(pages)-2+i]
		num := strconv.Itoa(p.Number)
		prefix := filepath.Join(dir, "appendix-"+num)
		if _, err := run(renderer, "-f", num, "-l", num, "-singlefile", "-r", "72", "-gray", absolute, prefix); err != nil {
			return false
		}
		f, err := os.Open(prefix + ".pgm")
		if err != nil {
			return false
		}
		b, err := io.ReadAll(io.LimitReader(f, 510000))
		f.Close()
		w := int(math.Ceil(p.Width))
		header := []byte(fmt.Sprintf("P5\n%d 842\n255\n", w))
		if err != nil || !bytes.HasPrefix(b, header) || len(b) != len(header)+842*w {
			return false
		}
		for _, v := range b[len(header)+w*edge:] {
			if v != 255 {
				return false
			}
		}
	}
	return true
}

// Only after full appendix verification. This older export paints the same
// one-bit screens on page two. Keep the existing image budget and preserve
// every ordinary illustration and the original raster.
func excludeAppendixScreens(p *GeometryPage, s *screenEvidence) bool {
	if len(p.Images) <= 128 || p.Number != 2 || p.Width != 595.22 || p.Height != 842 {
		return true
	}
	kept := make([]GeometryImage, 0, len(p.Images))
	for _, img := range p.Images {
		if !img.legacyTile {
			kept = append(kept, img)
			continue
		}
		if !validBox(img.Box) || !s.verify(img.source) {
			return false
		}
	}
	if len(kept) > 128 {
		return false
	}
	p.Images = kept
	return true
}
