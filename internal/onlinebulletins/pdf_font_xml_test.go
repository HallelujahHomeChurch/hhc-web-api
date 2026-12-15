package onlinebulletins

import (
	"io"
	"strings"
	"testing"
)

func TestLegacyFontReaderConvertsOnlyVerifiedAttribute(t *testing.T) {
	raw := string([]byte{0xa5, 0xfe, 0xaf, 0x75, 0xc3, 0x43, 0xc5, 0xe9})
	line := "\t<fontspec id=\"8\" size=\"10\" family=\"BAMCWG+" + raw + "\" color=\"#000000\"/>\n"
	for name, v := range map[string]string{"known": line, "different font": strings.Replace(line, "BAMCWG", "OTHERX", 1), "size": strings.Replace(line, "10", "12", 1), "text": "<text>" + raw + "</text>\n", "extra attribute": strings.Replace(line, "/>", " foo=\"1\"/>", 1), "continued": strings.Repeat("a", 4096) + line, "not terminated": strings.TrimSuffix(line, "\n"), "truncated": strings.Replace(line, raw, raw[:6], 1)} {
		t.Run(name, func(t *testing.T) {
			r := legacyFontReader(strings.NewReader(v))
			var out strings.Builder
			var buf [3]byte
			for {
				n, err := r.Read(buf[:])
				out.Write(buf[:n])
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			expected := v
			if name == "known" {
				expected = strings.Replace(line, raw, "全真顏體", 1)
			}
			if out.String() != expected {
				t.Fatal("wrong conversion")
			}
		})
	}
}
func TestHistoricalSingleGlyphSidebarRequiresDistinctPositions(t *testing.T) {
	p := GeometryPage{Number: 12, Width: 595.32, Height: 841.92}
	for j, s := range []string{"一看再看、百看不厭的", "家教會週報"} {
		for i, v := range []rune(s) {
			p.Texts = append(p.Texts, GeometryText{FontFamily: "JRDWLQ+DFGirl-W5-HK-BF", FontSize: 11, Text: string(v), Box: Box{X: (40.26 + 15*float64(j)) / p.Width, Y: (20.43696 + float64(i)*10.8 + float64(j)*27) / p.Height, Height: 11.04 / p.Height}})
		}
	}
	if len(singleGlyphSidebar(p)) != 15 {
		t.Fatal("expected two complete columns")
	}
	p.Texts[0] = p.Texts[1]
	p.Texts[0].Box.Y += .0001 / p.Height
	if singleGlyphSidebar(p) != nil {
		t.Fatal("misplaced duplicate accepted")
	}
}
