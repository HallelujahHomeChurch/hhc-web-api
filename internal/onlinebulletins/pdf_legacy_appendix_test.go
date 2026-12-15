package onlinebulletins

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func appendixFixture() []GeometryPage {
	p := make([]GeometryPage, 5)
	for i := range p {
		p[i] = GeometryPage{Number: i + 1, Width: 595.22, Height: 842}
	}
	text := func(s string, x, y, w, h float64) GeometryText {
		return GeometryText{Text: s, Box: Box{X: x / 595.22, Y: y / 842, Width: w / 595.22, Height: h / 842}, FontSize: 12, FontFamily: "DFGirl-W5-HK-BF"}
	}
	p[2].Texts = []GeometryText{text("小組詩歌", 100, 50, 50, 12)}
	p[3].Texts = []GeometryText{text("教會公佈欄", 270, 205, 71, 12), text("得勝與代求", 28, 460, 55, 11), text("家教會週報", 45, 80, -.228, 11.988), text("一看再看、百看不厭的", 30.09, 50.6, -.228, 11.988)}
	cols := appendixSidebar(p[3])
	if len(cols) == 2 {
		p[3].appendixTitle = true
		for i, v := range p[3].Texts {
			if b, ok := cols[v]; ok {
				p[3].Texts[i].Box = b
			}
		}
	}
	p[4].Texts = []GeometryText{text("主日敬拜服事表", 162.96, 85.596, 87.412, 12.468), text("服事", 23.1, 103.956, 58.074, 7.972), text("日期", 23.1, 121.956, 15.96, 7.972), text("信息", 107.46, 106.116, 30.338, 10.969), text("奉獻", 405, 160, 22, 11)}
	for i := 0; i < 110; i++ {
		p[4].Texts = append(p[4].Texts, text("欄", float64(30+i%10*40), float64(175+i/10*15), 10, 11))
	}
	return p
}
func TestLegacyAppendixProof(t *testing.T) {
	p := appendixFixture()
	if !appendixLayout(p) {
		t.Fatal("missing positive proof")
	}
	for k, alter := range map[string]func([]GeometryPage){
		"title":     func(p []GeometryPage) { p[3].appendixTitle = false },
		"hymns":     func(p []GeometryPage) { p[2].Texts = nil },
		"notice":    func(p []GeometryPage) { p[3].Texts[0].Text = "其他" },
		"prayers":   func(p []GeometryPage) { p[3].Texts[1].Text = "其他" },
		"hidden":    func(p []GeometryPage) { p[3].Texts[0].Box.Y = .90 },
		"earlier":   func(p []GeometryPage) { p[0].Texts = p[4].Texts[:1] },
		"dates":     func(p []GeometryPage) { p[4].Texts[2].Box.Y += .01 },
		"offering":  func(p []GeometryPage) { p[4].Texts[4].Text = "其他" },
		"tail":      func(p []GeometryPage) { p[4].Texts[5].Text = strings.Repeat("文", 30) },
		"body":      func(p []GeometryPage) { p[4].Texts[7].Text = "小組詩歌" },
		"mixed":     func(p []GeometryPage) { p[4].Width = 595 },
		"duplicate": func(p []GeometryPage) { p[4].Texts = append(p[4].Texts, p[4].Texts[1]) },
		"image":     func(p []GeometryPage) { p[4].Images = []GeometryImage{{}} },
		"order":     func(p []GeometryPage) { p[4].Number = 6 },
	} {
		p := appendixFixture()
		alter(p)
		if appendixLayout(p) {
			t.Error(k)
		}
	}
	p = p[:4]
	_, flags, err := filterTemplateV1Geometry(GeometryDocument{Pages: p})
	if err == nil && len(flags) == 0 {
		t.Fatal("title alone cannot authorize")
	}
	p[3].appendixExcluded = true
	doc, flags, err := filterTemplateV1Geometry(GeometryDocument{Pages: p})
	if err != nil || len(flags) != 0 || doc.Pages[3].backContentBottom != 760 || len(doc.Pages[3].Texts) != 4 {
		t.Fatal("back mask")
	}
}
func TestLegacyAppendixInk(t *testing.T) {
	d := t.TempDir()
	for _, dark := range []string{"", "4", "5"} {
		run := func(binary string, args ...string) ([]byte, error) {
			pixels := bytes.Repeat([]byte{255}, 596*842)
			if args[1] == dark {
				edge := 760
				if dark == "5" {
					edge = 420
				}
				pixels[596*edge] = 254
			}
			return nil, os.WriteFile(args[len(args)-1]+".pgm", append([]byte("P5\n596 842\n255\n"), pixels...), 0600)
		}
		if checkAppendixInk(appendixFixture(), "renderer", "source.pdf", d, run) != (dark == "") {
			t.Errorf("unexpected check for %q", dark)
		}
	}
}

func TestAppendixScreenProof(t *testing.T) {
	d := t.TempDir()
	b, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAABAAAAAQAQAAAAA3iMLMAAAAEUlEQVR4nGMIDWVYtYqBaBIAdscP8d62Zg0AAAAASUVORK5CYII=")
	if err != nil || os.WriteFile(filepath.Join(d, "tile.png"), b, 0600) != nil {
		t.Fatal("tile")
	}
	screens := &screenEvidence{dir: d}
	p := GeometryPage{Number: 2, Width: 595.22, Height: 842}
	p.Images = append(p.Images, GeometryImage{source: "art.png"})
	for i := 0; i < 128; i++ {
		p.Images = append(p.Images, GeometryImage{source: "tile.png", legacyTile: true, Box: Box{X: .5, Y: .5, Width: 3.84 / p.Width, Height: 3.84 / p.Height}})
	}
	p.Images[5].source = "other.png"
	if excludeAppendixScreens(&p, screens) || len(p.Images) != 129 {
		t.Fatal("missing proof")
	}
	p.Images[5].source = "tile.png"
	if !excludeAppendixScreens(&p, screens) || len(p.Images) != 1 || p.Images[0].source != "art.png" {
		t.Fatal("screen or ordinary illustration")
	}
}

func TestAppendixAlternateHeading(t *testing.T) {
	p := appendixFixture()
	p[4].Texts[0].Box.X = 145.92 / p[4].Width
	p[4].Texts[0].Box.Y = (103.956 - 17.4) / 842
	if !appendixLayout(p) {
		t.Fatal("alternate heading")
	}
	p[4].Texts[0].Box.Y += .0001
	if appendixLayout(p) {
		t.Fatal("unverified heading interval")
	}
}
