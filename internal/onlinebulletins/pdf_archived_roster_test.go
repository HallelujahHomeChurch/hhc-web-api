package onlinebulletins

import (
	"bytes"
	"image/png"
	"math"
	"testing"
)

func archivedRosterFixture(width float64) GeometryDocument {
	d := candidateGeometry()
	p := &d.Pages[3]
	*p = GeometryPage{Number: 4, Width: width, Height: 842}
	run := func(s string, x, y, w, h float64) GeometryText {
		return GeometryText{Text: s, FontSize: 11, FontFamily: "MingLiU", Box: Box{X: x / width, Y: y / 842, Width: w / width, Height: h / 842}}
	}
	p.Texts = []GeometryText{run("保留", 100, 300, 35, 10)}
	if width == 595 {
		p.Texts = append(p.Texts, run("主日敬拜服事表", 154.7999, 521.8647, 87.3667, 11.831), run("服事", 23.3995, 537.7397, 54.0057, 10.4813), run("日期", 23.3995, 549.7397, 16.1026, 10.4813))
	} else {
		p.Texts = append(p.Texts, run("主日敬拜服事表", 154.86, 543.6957, 87.4124, 12.4675), run("服事", 50.64, 559.5961, 18.0947, 7.972), run("日期", 26.6402, 571.5964, 15.96, 7.972))
	}
	excluded := run("排除", 110, 620, 40, 9)
	p.Texts = append(p.Texts, excluded)
	p.Glyphs = []GeometryGlyph{{Text: "排", Box: excluded.Box}}
	p.Images = []GeometryImage{{Box: excluded.Box}}
	p.Frames = []GeometryFrame{{Element: "summaryFrame", Box: excluded.Box}}
	return d
}

func TestArchivedRosterMasksNativeContentAndRaster(t *testing.T) {
	for _, width := range []float64{595, 595.22} {
		d := archivedRosterFixture(width)
		allowed, flags, err := filterTemplateV1Geometry(d)
		if err != nil || len(flags) != 0 {
			t.Fatalf("mask rejected for %.2f: %v %v", width, flags, err)
		}
		back := allowed.Pages[3]
		want := d.Pages[3].Texts[1].Box.Y*842 - 4
		if math.Abs(back.backContentBottom-want) > .001 || len(back.Texts) != 1 || back.Texts[0].Text != "保留" || len(back.Glyphs)+len(back.Images)+len(back.Frames) != 0 {
			t.Fatal("excluded data reached candidate")
		}
		output, err := PrepareRecognitionPages(d, recognitionRasters(t, 4))
		if err != nil || len(output) != 4 || len(output[3].Native) != 1 || output[3].Native[0].Text != "保留" {
			t.Fatal("recognition output mismatch", err)
		}
		im, err := png.Decode(bytes.NewReader(output[3].PNG))
		if err != nil {
			t.Fatal(err)
		}
		edge := int(math.Floor(want / 842 * float64(im.Bounds().Dy())))
		for y := 0; y < im.Bounds().Dy(); y++ {
			for x := 0; x < im.Bounds().Dx(); x++ {
				r, g, b, a := im.At(x, y).RGBA()
				if r != 65535 || a != 65535 || y >= edge && (g != 65535 || b != 65535) || y < edge && (g != 0 || b != 0) {
					t.Fatalf("wrong raster mask at %d,%d", x, y)
				}
			}
		}
	}
}

func TestArchivedRosterRejectsAmbiguousAndCrossingSources(t *testing.T) {
	for _, test := range []string{"absent", "duplicate", "embedded", "earlier", "in-band", "split", "misaligned", "unknown", "cross-image", "cross-text"} {
		t.Run(test, func(t *testing.T) {
			d := archivedRosterFixture(595)
			p := &d.Pages[3]
			b := p.Texts[1].Box
			b.Y -= 5 / 842.0
			switch test {
			case "absent":
				p.Texts[2].Text = "其他"
			case "duplicate":
				p.Texts = append(p.Texts, p.Texts[1])
			case "embedded":
				p.Texts[1].Text = "另見主日敬拜服事表"
			case "earlier":
				d.Pages[2].Texts = append(d.Pages[2].Texts, p.Texts[1])
			case "in-band":
				p.Texts[1].Box.Y = 470 / 842.0
			case "split":
				for i := 1; i <= 3; i++ {
					p.Texts[i].Box.Y -= 440 / 842.0
				}
			case "misaligned":
				p.Texts[3].Box.Y += .001
			case "unknown":
				p.Texts[1].Box.Width += .001
			case "cross-image":
				p.Images[0].Box = b
			case "cross-text":
				p.Texts[4].Box = b
			}
			allowed, flags, err := filterTemplateV1Geometry(d)
			if err != nil || len(flags) == 0 || !flags[0].Blocking {
				t.Fatal("unsafe source accepted")
			}
			back := allowed.Pages[3]
			if len(back.Images) > 0 || len(back.Texts) > 1 || len(back.Texts) == 1 && back.Texts[0].Text != "保留" {
				t.Fatal("private content retained")
			}
			if _, err := PrepareRecognitionPages(d, recognitionRasters(t, 4)); err == nil {
				t.Fatal("unsafe page reached recognition")
			}
		})
	}
}
