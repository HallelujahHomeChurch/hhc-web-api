package onlinebulletins

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
)

func TestLegacyA4VerticalSidebarRequiresBothFixedColumns(t *testing.T) {
	const columns = `<text top="38.6459" left="47.7626" width="-0.180072" height="10.96902" font="0">家教會週報</text><text top="11.6459" left="34.2626" width="-0.180072" height="10.96902" font="0">一看再看、百看不厭的</text>`
	const split = `<text top="23.7059" left="54.7826" width="0" height="10.96902" font="0">家</text><text top="34.74629" left="54.7826" width="0" height="10.96902" font="0">教會週報</text><text top="-2.0941" left="39.7226" width="-0.180072" height="10.96902" font="0">一看再看</text><text top="40.445714" left="39.7226" width="-0.180072" height="10.96902" font="0">、</text><text top="50.525354" left="39.7226" width="-0.180072" height="10.96902" font="0">百看不厭的</text>`
	const overflow = `<text top="230" left="530" width="100" height="11" font="0">資訊</text>`
	for _, tc := range []struct {
		name, markup string
		number       int
		accepted     bool
	}{
		{"horizontal announcement preserved", columns + `<text top="169.1157" left="32.819484" width="131.641416" height="10.96902" font="0">公告</text>`, 4, true},
		{"whole", columns, 4, true}, {"split", split, 4, true},
		{"wrong page", columns, 3, false}, {"interior page numbered four", columns, 4, false},
		{"wrong paper", columns, 4, false}, {"wrong wording", strings.Replace(columns, "家教會週報", "家教會週刊", 1), 4, false},
		{"missing title", strings.Replace(columns, "家教會週報", "", 1), 4, false}, {"duplicated", columns + columns, 4, false},
		{"wrong size", strings.Replace(columns, "10.96902", "8", 1), 4, false}, {"wrong position", strings.Replace(columns, "38.6459", "338.6459", 1), 4, false},
		{"bad advance", strings.Replace(split, "40.445714", "55.12", 1), 4, false},
		{"huge negative width", strings.Replace(columns, "-0.180072", "-21", 1), 4, false},
		{"other overflow", columns + overflow, 4, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var src strings.Builder
			src.WriteString("<pdf2xml>")
			pages := make([]Page, 4)
			if tc.name == "interior page numbered four" {
				pages = make([]Page, 5)
			}
			for i := range pages {
				pages[i] = Page{Width: 595.22, Height: 842}
				if tc.name == "wrong paper" {
					pages[i].Width = 595.32
				}
				fmt.Fprintf(&src, `<page number="%d" width="595.22" height="842"><fontspec id="0" size="11" family="MingLiU"/><text top="200" left="90" width="110" height="11" font="0">保留內容</text>`, i+1)
				if i+1 == tc.number {
					src.WriteString(tc.markup)
				}
				src.WriteString("</page>")
			}
			src.WriteString("</pdf2xml>")
			doc, err := parseGeometryXML(strings.NewReader(src.String()), pages)
			if !tc.accepted {
				if !errors.Is(err, ErrInvalidGeometry) {
					t.Fatalf("accepted malformed sidebar: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			back := doc.Pages[len(pages)-1]
			if len(back.Texts) != 1+strings.Count(tc.markup, "<text ") || back.Texts[len(back.Texts)-1].Text != "保留內容" {
				t.Fatal("text lost")
			}
			for _, col := range backSidebarColumns {
				parts := backSidebarColumnParts(back, col.text)
				if len(parts) == 0 || lineText(geometryLine{parts: parts}) != col.text {
					t.Fatal("column text changed")
				}
				for _, p := range parts {
					if !geometryBox(p.Box) {
						t.Fatal("invalid box")
					}
				}
			}
			if tc.name == "horizontal announcement preserved" && back.Texts[2].Text != "公告" {
				t.Fatal("announcement changed")
			}
			if tc.name == "whole" {
				b := back.Texts[0].Box
				if math.Abs(b.X*595.22-28.773) > .02 || math.Abs(b.Y*842-30.092) > .02 || math.Abs(b.Width*595.22-10.98) > .02 || math.Abs(b.Height*842-108.18) > .02 {
					t.Fatalf("wrong rotated bounds: %+v", b)
				}
			}
		})
	}
}

func TestSignedSmallImageExtent(t *testing.T) {
	for _, tc := range []struct {
		width, height, top, src string
		ok                      bool
	}{
		{"3.6", "-4", "200", "page.png", true},
		{"4", "-4", "1", "page.png", false},
		{"3.6", "-6", "200", "page.png", false},
		{"3.6", "0", "200", "page.png", false},
		{"30", "-4", "200", "page.png", false},
		{"3.6", "-4", "200", "", false},
	} {
		xml := fmt.Sprintf(`<pdf2xml><page number="1" width="595" height="842"><image top="%s" left="44" width="%s" height="%s" src="%s"/></page></pdf2xml>`, tc.top, tc.width, tc.height, tc.src)
		doc, err := parseGeometryXML(strings.NewReader(xml), []Page{{Width: 595.22, Height: 842}})
		if !tc.ok {
			if !errors.Is(err, ErrInvalidGeometry) {
				t.Fatal("invalid image accepted")
			}
			continue
		}
		if err != nil || len(doc.Pages[0].Images) != 1 {
			t.Fatalf("image lost: %v", err)
		}
		img := doc.Pages[0].Images[0]
		if img.source != tc.src || math.Abs(img.Box.Y*842-196) > 1e-7 || math.Abs(img.Box.Height*842-4) > 1e-7 {
			t.Fatal("flipped bounds changed")
		}
	}
}
func TestHistoricalPaperPairs(t *testing.T) {
	if !supportedTemplatePaper(GeometryPage{Width: 595.22, Height: 842}) || supportedTemplatePaper(GeometryPage{Width: 595.22, Height: 841.92}) || supportedTemplatePaper(GeometryPage{Width: 595.32, Height: 842}) {
		t.Fatal("unverified A4 combination")
	}
}

func TestLegacyPaddedRowChecksGlyphsBeforeAdmittingRightOverflow(t *testing.T) {
	const text = "內文    "
	row := GeometryText{Text: text, FontSize: 13, Box: Box{X: .90, Y: .2, Width: .105, Height: .016}}
	g1 := GeometryGlyph{Text: "內", Box: Box{X: .90, Y: .2, Width: .022, Height: .016}}
	g2 := GeometryGlyph{Text: "文", Box: Box{X: .922, Y: .2, Width: .022, Height: .016}}
	for _, tc := range []struct {
		name   string
		glyphs []GeometryGlyph
		valid  bool
	}{
		{"match", []GeometryGlyph{g1, g2}, true},
		{"missing", []GeometryGlyph{g1}, false},
		{"no evidence", nil, false},
		{"duplicate", []GeometryGlyph{g1, g1, g2}, false},
		{"wrong order", []GeometryGlyph{{Text: g2.Text, Box: g1.Box}, {Text: g1.Text, Box: g2.Box}}, false},
		{"out of bounds", []GeometryGlyph{g1, {Text: "文", Box: Box{X: .99, Y: .2, Width: .02, Height: .016}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := GeometryPage{Number: 1, Width: 595.22, Height: 842, Texts: []GeometryText{row}, Glyphs: tc.glyphs}
			err := resolveLegacyPaddedRows(&p)
			if !tc.valid {
				if !errors.Is(err, ErrInvalidGeometry) {
					t.Fatal("invalid evidence accepted")
				}
				return
			}
			out := p.Texts[0]
			if err != nil || out.Text != text || out.Box.X != row.Box.X || out.Box.Y != row.Box.Y || out.Box.Height != row.Box.Height || out.Box.X+out.Box.Width != g2.Box.X+g2.Box.Width {
				t.Fatalf("invalid repair: %+v %v", out, err)
			}
		})
	}
}
func TestLegacyOverflowDeferredOnlyForRecognitionBody(t *testing.T) {
	const valid = `<page number="1" width="595.22" height="842"><fontspec id="0" size="13" family="MingLiU"/><text top="100" left="540" width="58" height="13" font="0">內文    </text></page>`
	const rest = `<page number="2" width="595.22" height="842"></page><page number="3" width="595.22" height="842"></page><page number="4" width="595.22" height="842"></page>`
	for _, tc := range []struct {
		name, markup    string
		recognition, ok bool
	}{
		{"recognition", valid + rest, true, true},
		{"standalone", valid + rest, false, false},
		{"hymn", valid + strings.Split(rest, "<page number=\"3\"")[0], true, false},
		{"back", valid, true, false},
		{"nonspace ending", strings.Replace(valid, "內文    ", "內文    甲", 1) + rest, true, false},
		{"oversize", strings.Replace(valid, `width="58"`, `width="80"`, 1) + rest, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pages := make([]Page, strings.Count(tc.markup, "<page"))
			for i := range pages {
				pages[i] = Page{Width: 595.22, Height: 842}
			}
			_, err := parseGeometryXMLForRecognition(strings.NewReader("<pdf2xml>"+tc.markup+"</pdf2xml>"), pages, tc.recognition)
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected geometry status: %v", err)
			}
		})
	}
}

func TestLegacyMastheadKeepsExactHistoricalTagline(t *testing.T) {
	const columns = `<text top="18.1858" left="53.9426" width="-0.180072" height="10.96902" font="0">家教會週報</text><text top="-3.4141" left="38.9426" width="-0.180072" height="10.96902" font="0">一看再看、百看不厭</text>`
	for _, tc := range []struct {
		name, markup string
		ok           bool
	}{
		{"original", columns, true},
		{"unknown text", strings.Replace(columns, "厭", "煩", 1), false},
		{"truncated", strings.Replace(columns, "厭", "", 1), false},
		{"unrelated position", strings.Replace(columns, "18.1858", "23.5858", 1), false},
		{"wrong spacing", strings.Replace(columns, "53.9426", "53.4", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pages := make([]Page, 4)
			var xml strings.Builder
			xml.WriteString("<pdf2xml>")
			for i := range pages {
				pages[i] = Page{Width: 595.22, Height: 842}
				fmt.Fprintf(&xml, `<page number="%d" width="595.22" height="842"><fontspec id="0" size="11" family="MingLiU"/><text top="200" left="90" width="110" height="11" font="0">保留內容</text>`, i+1)
				if i == 3 {
					xml.WriteString(tc.markup)
				}
				xml.WriteString("</page>")
			}
			xml.WriteString("</pdf2xml>")
			doc, err := parseGeometryXML(strings.NewReader(xml.String()), pages)
			if !tc.ok {
				if !errors.Is(err, ErrInvalidGeometry) {
					t.Fatal("unverified column admitted")
				}
				return
			}
			if err != nil || len(doc.Pages[3].Texts) != 3 || doc.Pages[3].Texts[0].Text != "一看再看、百看不厭" || doc.Pages[3].Texts[1].Text != "家教會週報" {
				t.Fatal("historical wording changed")
			}
		})
	}
}

func TestHistoricalEmptyFormNeedsIndependentEvidence(t *testing.T) {
	const legacy = "Pages: 18\nEncrypted: no\nJavaScript: no\nForm: AcroForm\n"
	if _, err := supportedPDFInfo([]byte(legacy)); err == nil {
		t.Fatal("unverified form")
	}
	if _, err := checkedPDFInfo([]byte(legacy), func() bool { return false }); err == nil {
		t.Fatal("invalid evidence accepted")
	}
	if count, err := checkedPDFInfo([]byte(legacy), func() bool { return true }); err != nil || count != 18 {
		t.Fatal("verified empty form rejected")
	}
	for _, bad := range []string{
		legacy + "Form: none\n",
		strings.Replace(legacy, "JavaScript: no", "JavaScript: yes", 1),
		strings.Replace(legacy, "Encrypted: no", "Encrypted: yes", 1),
		strings.Replace(legacy, "AcroForm", "XFA", 1),
		strings.Replace(legacy, "18", "41", 1),
	} {
		if _, err := checkedPDFInfo([]byte(bad), func() bool { t.Fatal("unexpected evidence request"); return true }); err == nil {
			t.Fatal("unsupported source accepted")
		}
	}
}

func TestHistoricalRosterMaskNeedsHeadingAndColumnLabels(t *testing.T) {
	for _, tc := range []struct {
		y                      float64
		missing, duplicate, ok bool
	}{
		{477.32, false, false, true}, {427.33, false, false, true}, {506.08, false, false, true}, {544.06, false, false, true}, {520, false, false, false}, {506.08, true, false, false}, {506.08, false, true, false},
	} {
		pages := make([]GeometryPage, 4)
		for i := range pages {
			pages[i] = GeometryPage{Number: i + 1, Width: 595.22, Height: 842}
		}
		part := func(text string, y float64) GeometryText {
			return GeometryText{Text: text, Box: Box{X: 154.86 / 595.22, Y: y / 842, Width: 87.41 / 595.22, Height: 12.47 / 842}}
		}
		p := &pages[3]
		p.Texts = []GeometryText{part("保留", 310), part("主日敬拜服事表", tc.y), part("日期", tc.y+20), part("排除", tc.y+48)}
		if !tc.missing {
			p.Texts = append(p.Texts, part("服事", tc.y+24))
		}
		if tc.duplicate {
			p.Texts = append(p.Texts, part("主日敬拜服事表", tc.y+20))
		}
		p.Glyphs = []GeometryGlyph{{Text: "排", Box: p.Texts[3].Box}}
		p.Images = []GeometryImage{{Box: p.Texts[3].Box}}
		document, issues, err := filterTemplateV1Geometry(GeometryDocument{Pages: pages})
		if err != nil || (len(issues) == 0) != tc.ok {
			t.Fatalf("unexpected roster decision %+v %v", tc, err)
		}
		back := document.Pages[3]
		if !tc.ok {
			if len(back.Texts) > 0 {
				t.Fatal("unverified page retained")
			}
			continue
		}
		if len(back.Texts) != 1 || back.Texts[0].Text != "保留" || len(back.Glyphs) != 0 || len(back.Images) != 0 || math.Abs(backContentBottom(back)-(tc.y-4)) > .01 {
			t.Fatal("roster mask failed")
		}
	}
}

func TestOnlyVerifiedFooterCanDiscardZeroAdvance(t *testing.T) {
	p := GeometryPage{Width: 595.32, Height: 841.92, Number: 18}
	b := Box{X: 471.34 / p.Width, Y: 768.878 / p.Height, Height: 9.96 / p.Height}
	if excludedBackOverflow(p, b) {
		t.Fatal("footer not proven")
	}
	p.Texts = []GeometryText{{Text: "主日敬拜服事表", Box: Box{X: .25, Y: 464.91 / p.Height, Width: .15, Height: .015}}}
	if !excludedBackOverflow(p, b) {
		t.Fatal("excluded vertical marker rejected")
	}
	b.Y = 460 / p.Height
	if excludedBackOverflow(p, b) {
		t.Fatal("content above roster discarded")
	}
}

func TestHistoricalSecondPageHeader(t *testing.T) {
	for _, tc := range []struct {
		page int
		top  string
		want bool
	}{{2, "-0.24", true}, {1, "-0.24", false}, {2, "-0.37", false}} {
		var src strings.Builder
		src.WriteString("<pdf2xml>")
		pages := make([]Page, 4)
		for i := range pages {
			pages[i] = Page{Width: 595.22, Height: 842}
			fmt.Fprintf(&src, `<page number="%d" width="595" height="842">`, i+1)
			if i+1 == tc.page {
				fmt.Fprintf(&src, `<image top="%s" left="12.48" width="454.08" height="109.44" src="img.png"/>`, tc.top)
			}
			src.WriteString("</page>")
		}
		src.WriteString("</pdf2xml>")
		doc, err := parseGeometryXMLForRecognition(strings.NewReader(src.String()), pages, true)
		if err != nil {
			t.Fatal(err)
		}
		b := doc.Pages[tc.page-1].Images[0].Box
		if validBox(b) != tc.want || tc.want && math.Abs(b.Height*842-109.2) > .0001 {
			t.Fatal("unexpected header bounds")
		}
	}
}

func TestHistoricalTileReferencesKeepImageBudget(t *testing.T) {
	tile := GeometryImage{Width: 16, Height: 16, legacyTile: true, SHA256: strings.Repeat("a", 64)}
	for _, tc := range []struct {
		name  string
		kind  string
		extra int
	}{{"known tile", "tile", 32}, {"unverified", "normal", 0}, {"different pixels", "size", 0}, {"different bytes", "distinct", 0}} {
		t.Run(tc.name, func(t *testing.T) {
			var b pdfImageBudget
			for i := 0; i < 233; i++ {
				v := tile
				switch tc.kind {
				case "normal":
					v.legacyTile = false
				case "size":
					v.Width = 32
				case "distinct":
					v.SHA256 = fmt.Sprintf("%064x", i)
				}
				if b.accept(v) != (i < 200+tc.extra) {
					t.Fatalf("wrong budget at placement %d", i)
				}
			}
		})
	}
}

func TestHistoricalPaddingInsideXMLToleranceStillNeedsGlyphs(t *testing.T) {
	row := GeometryText{Text: "字        ", FontSize: 13, Box: Box{X: .92, Y: .3, Width: .081, Height: .016}}
	page := GeometryPage{Width: 595.22, Height: 842, Texts: []GeometryText{row}}
	if !geometryBox(row.Box) || validBox(row.Box) {
		t.Fatal("test did not exercise tolerance gap")
	}
	if !errors.Is(resolveLegacyPaddedRows(&page), ErrInvalidGeometry) {
		t.Fatal("unverified padding")
	}
	page.Glyphs = []GeometryGlyph{{Text: "字", Box: Box{X: .92, Y: .3, Width: .022, Height: .016}}}
	if err := resolveLegacyPaddedRows(&page); err != nil || page.Texts[0].Text != row.Text || !validBox(page.Texts[0].Box) {
		t.Fatal("failed to preserve padded text")
	}
}
