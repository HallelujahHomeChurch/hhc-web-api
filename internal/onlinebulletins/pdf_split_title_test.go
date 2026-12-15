package onlinebulletins

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestHistoricalSplitVerticalTitleRetainsEveryRun(t *testing.T) {
	for _, name := range []string{"1398", "1397", "missing", "unrelated", "displaced", "wrong width", "mixed family", "extra", "inside"} {
		t.Run(name, func(t *testing.T) {
			y := 6.7858
			if name == "1397" {
				y = 21.7858
			}
			var xml strings.Builder
			xml.WriteString("<pdf2xml>")
			pages := make([]Page, 4)
			for i := range pages {
				pages[i] = Page{Width: 595.22, Height: 842}
				fmt.Fprintf(&xml, `<page number="%d" width="595" height="842"><fontspec id="0" size="11" family="MingLiU"/><fontspec id="1" size="11" family="Other"/><text top="220" left="95" width="100" height="11" font="0">保留內容</text>`, i+1)
				if (i == 3 && name != "inside") || (i == 2 && name == "inside") {
					for j, word := range []string{"一看再看", "、", "百", "看不厭的", "家教會週", "報"} {
						x, horiz, font := 41.5826, 0.0, 0
						if j >= 4 {
							x = 56.6426
							horiz = .240462
						}
						if j == 5 {
							switch name {
							case "missing":
								continue
							case "unrelated":
								word = "刊"
							case "displaced":
								x += .01 * 3
							case "wrong width":
								horiz = .3
							case "mixed family":
								font = 1
							}
						}
						fmt.Fprintf(&xml, `<text top="%.6f" left="%.6f" width="%.6f" height="10.96902" font="%d">%s</text>`, y+[]float64{0, 41.40009, 49.86018, 60.90057, 24.42010, 69.241558}[j], x, horiz, font, word)
					}
					if name == "extra" {
						xml.WriteString(`<text top="55" left="81" width="0" height="11" font="0">字</text>`)
					}
				}
				xml.WriteString("</page>")
			}
			xml.WriteString("</pdf2xml>")
			d, err := parseGeometryXML(strings.NewReader(xml.String()), pages)
			if name != "1397" && name != "1398" {
				if !errors.Is(err, ErrInvalidGeometry) {
					t.Fatal("unexpected acceptance")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			back := d.Pages[3]
			if len(back.Texts) != 7 || back.Texts[6].Text != "保留內容" {
				t.Fatal("text lost")
			}
			for _, column := range backSidebarColumns {
				parts := backSidebarColumnParts(back, column.text)
				if lineText(geometryLine{parts: parts}) != column.text {
					t.Fatal("wrong column")
				}
				for _, part := range parts {
					if math.Abs(part.Box.Width*back.Width-10.98) > .001 {
						t.Fatal("unrepaired glyph")
					}
				}
			}
		})
	}
}
