package onlinebulletins

import (
	"fmt"
	"testing"
)

func TestSymbolPunctuationNeedsFontEvidence(t *testing.T) {
	doc := GeometryDocument{Pages: []GeometryPage{{Texts: []GeometryText{{FontFamily: "CIDFont+F1"}, {FontFamily: "CIDFont+F2"}, {FontFamily: "CIDFont+F3"}}}}}
	if err := restoreEmbeddedFontNames(&doc, []byte(`[{"CIDFont+F1":["Symbol","SymbolMT"],"CIDFont+F2":["Wingdings"],"CIDFont+F3":["Symbol","PMingLiU"]}]`)); err != nil {
		t.Fatal(err)
	}
	for i, part := range doc.Pages[0].Texts {
		part.Text = "\uf021"
		part.FontSize = 12
		part.Box = Box{X: .1, Y: .2, Width: .01, Height: .02}
		b, _, issues, err := paragraphBlock("body", 1, []geometryLine{{page: 3, width: 612, height: 792, parts: []GeometryText{part}}})
		if err != nil || i == 0 && (privateBlockText(b) != "!" || len(issues) != 0) || i != 0 && privateBlockText(b) != "\uf021" {
			t.Fatalf("font %d: %v %v", i, err, issues)
		}
	}
}

func TestTopicWithMeasuredParentheticalOutsideFrame(t *testing.T) {
	for _, tc := range []struct {
		text  string
		width float64
		want  bool
	}{
		{"主題(附註) ", .04, true},
		{"主題（附註）", .04, true},
		{"主題(附註)", .02, false},
		{"主題(附註)", .06, false},
		{"主題(附註)其他", .04, false},
		{"主題～作者", .04, false},
		{"主題(附註）", .04, false},
	} {
		var glyphs []GeometryGlyph
		for i, r := range []rune(tc.text) {
			if r != ' ' {
				glyphs = append(glyphs, GeometryGlyph{Text: string(r), Box: Box{X: .1 + .02*float64(i), Y: .3, Width: .02, Height: .02}})
			}
		}
		line := geometryLine{width: 612, height: 792, parts: []GeometryText{{Text: tc.text, FontSize: 12, Box: Box{X: .1, Y: .3, Width: .02 * float64(len([]rune(tc.text))), Height: .02}}}}
		frames := []GeometryFrame{{Element: "bodyHeadingFrame", Box: Box{X: .1, Y: .3, Width: tc.width, Height: .02}}}
		if annotatedTopic([]geometryLine{line}, frames, glyphs) != tc.want || annotatedTopic([]geometryLine{line}, frames, nil) || line.parts[0].Text != tc.text {
			t.Errorf("unexpected result for %q width %v", tc.text, tc.width)
		}
	}
}

func TestRecognitionKeepsAnnotatedTopicAndSymbol(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	p := &source.Pages[1]
	for i, text := range []string{"主題(附註)", "\uf021"} {
		box := Box{X: .15, Y: .45 + .05*float64(i), Width: .02 * float64(len([]rune(text))), Height: .015}
		part := GeometryText{Text: text, FontSize: 12, Box: box, FontFamily: "MingLiU"}
		role := "body_topic"
		if i == 0 {
			frame := box
			frame.Width = .04
			p.Frames = append(p.Frames, GeometryFrame{Element: "bodyHeadingFrame", Box: frame})
			for j, r := range []rune(text) {
				g := box
				g.Width = .02
				g.X += float64(j) * .02
				p.Glyphs = append(p.Glyphs, GeometryGlyph{Text: string(r), Box: g})
			}
		} else {
			role = "body_paragraph"
			part.FontFamily = "ABCDEF+SymbolMT"
		}
		p.Texts = append(p.Texts, part)
		id := fmt.Sprintf("p2-t%d", len(pages[1].Native)+i+1)
		results[1].Blocks = append(results[1].Blocks, RecognitionBlock{Mode: "native", Role: role, Group: "article", Text: text, SourceIDs: []string{id}, Box: box})
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, len(source.Pages)))
	if err != nil {
		t.Fatal(err)
	}
	candidate, issues, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets, "v13")
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range issues {
		if issue.Code == "topic_frame_unverified" || issue.Code == "unknown_font_role" {
			t.Fatal(issue)
		}
	}
	blocks := candidate.Document.Components[1].BodySection.Blocks
	if len(blocks) != 3 || !blocks[1].Sentences[0].Source.FramedTopic || privateBlockText(blocks[1]) != "主題(附註)" || privateBlockText(blocks[2]) != "!" {
		t.Fatal("source content or topic lost")
	}
}

func TestMeasuredTopicAcrossFontRuns(t *testing.T) {
	for _, tc := range []struct {
		parts []string
		edge  float64
		want  string
	}{
		{[]string{"標題", "(", "附註", ") "}, .14, "framed"},
		{[]string{"標題", "（", "附註", "）"}, .14, "framed"},
		{[]string{"標題", "～", "副題"}, .197, "framed"},
		{[]string{"標題", "～", "副題"}, .195, "review"},
		{[]string{"標題", "～", "作者"}, .14, "review"},
		{[]string{"標題", "(", "附註", ")另文"}, .14, "review"},
	} {
		var glyphs []GeometryGlyph
		line := geometryLine{width: 600, height: 800}
		x := .1
		for _, part := range tc.parts {
			span := GeometryText{Text: part, Box: Box{X: x, Y: .3, Height: .02, Width: .02 * float64(len([]rune(part)))}, FontSize: 12}
			line.parts = append(line.parts, span)
			for _, r := range part {
				if r != ' ' {
					glyphs = append(glyphs, GeometryGlyph{Text: string(r), Box: Box{X: x, Y: .3, Width: .02, Height: .02}})
				}
				x += .02
			}
		}
		frames := []GeometryFrame{{Element: "bodyHeadingFrame", Box: Box{X: .1, Y: .3, Height: .02, Width: tc.edge - .1}}}
		check := func(g []GeometryGlyph) string {
			return recognitionTopicFrameStatus("body_topic", []geometryLine{line}, frames, g, true)
		}
		if got := check(glyphs); got != tc.want || check(glyphs[1:]) != "review" {
			t.Errorf("edge %v got %s", tc.edge, got)
		}
	}
}
