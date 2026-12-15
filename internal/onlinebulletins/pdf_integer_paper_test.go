package onlinebulletins

import (
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Synthetic 1-bit screens and a single-pixel change repeated in each quadrant.
func TestIntegerPaperScreens(t *testing.T) {
	dir := t.TempDir()
	screens := &screenEvidence{dir: dir}
	for i, encoded := range []string{
		"iVBORw0KGgoAAAANSUhEUgAAABAAAAAQAQAAAAA3iMLMAAAAEUlEQVR4nGMIDWVYtYqBaBIAdscP8d62Zg0AAAAASUVORK5CYII=",
		"iVBORw0KGgoAAAANSUhEUgAAABAAAAAQAQAAAAA3iMLMAAAAGklEQVR4nGNgYGAQFAQSDKGhIFJUFMHGJg4AQsADQa+MVDoAAAAASUVORK5CYII=",
		"iVBORw0KGgoAAAANSUhEUgAAABAAAAAQAQAAAAA3iMLMAAAAHElEQVR4nGNgYGAQFAQSDKGhDIyMDKKiUDYOcQBDGgNFelt1+gAAAABJRU5ErkJggg==",
		"iVBORw0KGgoAAAANSUhEUgAAABAAAAAQAQAAAAA3iMLMAAAADElEQVR4nGNgIA0AAAAwAAEWiZrRAAAAAElFTkSuQmCC",
	} {
		data, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("tile%d.png", i)
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
		if screens.verify(name) != (i < 2) {
			t.Fatalf("unexpected tile %d", i)
		}
	}
	if screens.verify("../tile0.png") || screens.verify("/elsewhere/tile0.png") || screens.verify("missing.png") {
		t.Fatal("unexpected file")
	}
	for _, tc := range []struct {
		page, count int
		name        string
		want        error
	}{
		{1, 800, "tile0.png", nil}, {2, 1024, "tile1.png", nil}, {4, 500, "tile0.png", nil}, {3, 1, "tile0.png", ErrInvalidGeometry},
		{4, 1, "tile2.png", ErrInvalidGeometry}, {1, 14001, "tile0.png", ErrGeometryLimits},
	} {
		var xml strings.Builder
		pages := make([]Page, 4)
		xml.WriteString("<pdf2xml>")
		for i := range pages {
			pages[i] = Page{Width: 595, Height: 842}
			fmt.Fprintf(&xml, `<page number="%d" width="595" height="842">`, i+1)
			if i+1 == tc.page {
				for j := 0; j < tc.count; j++ {
					fmt.Fprintf(&xml, `<image top="63.9596" left="203.28" width="3.84" height="-3.84" src="%s"/>`, tc.name)
				}
				xml.WriteString(`<image top="130" left="50" width="120" height="70" src="photo.png"/>`)
			}
			xml.WriteString("</page>")
		}
		xml.WriteString("</pdf2xml>")
		doc, err := parseGeometryXMLWithScreens(strings.NewReader(xml.String()), pages, true, screens)
		if !errors.Is(err, tc.want) {
			t.Fatalf("%+v: %v", tc, err)
		}
		if err == nil {
			images := doc.Pages[tc.page-1].Images
			if len(images) != 1 || images[0].source != "photo.png" {
				t.Fatal("ordinary photo changed")
			}
			if _, err := parseGeometryXMLForRecognition(strings.NewReader(xml.String()), pages, true); !errors.Is(err, ErrGeometryLimits) {
				t.Fatal("missing raster proof")
			}
		}
	}
}

func TestIntegerPaperMasthead(t *testing.T) {
	p := GeometryPage{Number: 12, Width: 595, Height: 842}
	for index, title := range []string{"家教會週報", "一看再看、百看不厭"} {
		for _, offset := range [][2]float64{{0, 0}, {-.24, .24}, {0, .24}, {-.24, 0}} {
			for i, r := range []rune(title) {
				x := 44.40 - float64(index)*15 + offset[0]
				y := 32.27 - float64(index)*23.52 + float64(i)*11.78 + offset[1]
				p.Texts = append(p.Texts, GeometryText{Text: string(r), FontSize: 12, Box: Box{X: x / 595, Y: y / 842, Height: 11.04 / 842}})
			}
		}
	}
	boxes := integerSidebar(p)
	if len(boxes) != 56 || math.Abs(boxes[p.Texts[0]].Y*842-41.37) > .01 {
		t.Fatal("missing ink cells")
	}
	for _, change := range []func(*GeometryPage){
		func(p *GeometryPage) { p.Width = 595.01 }, func(p *GeometryPage) { p.Texts = p.Texts[:55] },
		func(p *GeometryPage) { p.Texts[0].Text = "印" }, func(p *GeometryPage) { p.Texts[1].Box.Y += .02 },
		func(p *GeometryPage) { p.Texts[5] = p.Texts[0] }, func(p *GeometryPage) { p.Texts[0].Box.Width = -.01 },
	} {
		q := p
		q.Texts = append([]GeometryText(nil), p.Texts...)
		change(&q)
		if integerSidebar(q) != nil {
			t.Fatal("unverified column accepted")
		}
	}
	q := GeometryPage{Number: 12, Width: 595.22, Height: 842}
	for i, text := range []string{"家教會週報", "一看再看、百看不厭"} {
		q.Texts = append(q.Texts, GeometryText{Text: text, FontFamily: "ABCDEF+DFGirl-W5-HK-BF", FontSize: 12, Box: Box{
			X: (47.8294 - float64(i)*15) / q.Width, Y: (30.8491 - float64(i)*23.58) / q.Height, Width: []float64{-.228, -.2268}[i] / q.Width, Height: 11.988 / q.Height}})
	}
	if len(integerSidebar(q)) != 2 {
		t.Fatal("two tracked runs lost")
	}
	for i := range q.Texts {
		q.Texts[i].Box.Y -= 9 / q.Height
	}
	if boxes := integerSidebar(q); len(boxes) != 2 || !validBox(boxes[q.Texts[1]]) {
		t.Fatal("verified raised columns lost")
	}
	for i := range q.Texts {
		q.Texts[i].Box.Y -= .1 / q.Height
	}
	if integerSidebar(q) != nil {
		t.Fatal("unverified raised columns accepted")
	}
	for i := range q.Texts {
		q.Texts[i].Box.Y += .1 / q.Height
	}
	q.Texts[0].FontFamily = "other"
	if integerSidebar(q) != nil {
		t.Fatal("unexpected tracking font")
	}
}
