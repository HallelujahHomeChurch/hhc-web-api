package onlinebulletins

import "testing"

func TestRestoreSplitTitleRequiresCorroboration(t *testing.T) {
	for _, tc := range []struct {
		prefix, font, prose string
		occupied, want      bool
	}{
		{"美 ", "DFKai-SB", "看見美好的明天。", false, true},
		{"美 ", "DFKai-SB", "看見美好的明天。", true, false},
		{"美 ", "DFKai-SB", "看見好的明天。", false, false},
		{"美 ", "Arial", "看見美好的明天。", false, false},
		{"1 ", "DFKai-SB", "看見1好的明天。", false, false},
	} {
		prefix := GeometryText{Text: tc.prefix, FontFamily: tc.font, FontSize: 13, Box: Box{X: .14, Y: .89, Width: .03, Height: .02}}
		box := Box{X: .14, Y: .08, Width: .09, Height: .02}
		heading := GeometryText{Text: "好的明天～作者", FontFamily: "DFKai-SB", FontSize: 13, Box: box}
		first := Sentence{ID: "first", Source: &SourceLocation{Page: 3, StartsPDFPage: true, Box: box}, Spans: []Span{{Text: "好的明天"}}}
		body := BodySection{
			Title:  Block{ID: "title", Sentences: []Sentence{first}},
			Blocks: []Block{{Sentences: []Sentence{{Spans: []Span{{Text: tc.prose}}}}}},
		}
		doc := Document{Components: []Component{{BodySection: &body}}, LayoutManifest: LayoutManifest{RendererVersion: "v13", Pages: make([]LayoutPage, 5)}}
		doc.LayoutManifest.Pages[2].Slots = []Slot{{BlockID: "title", SourceLine: true, Fragments: []Fragment{{SentenceID: "first", End: 4}}}}
		if tc.occupied {
			doc.LayoutManifest.Pages[1].Slots = []Slot{{Box: prefix.Box}}
		}
		source := GeometryDocument{Pages: make([]GeometryPage, 5)}
		source.Pages[1].Texts = []GeometryText{prefix}
		source.Pages[2].Texts = []GeometryText{heading, {Text: tc.prose}}
		source.Pages[2].Frames = []GeometryFrame{{Element: "bodyHeadingFrame", Box: box}}
		restoreSplitTitles(&doc, source)
		restoreSplitTitles(&doc, source)
		want := "好的明天"
		if tc.want {
			want = "美" + want
		}
		if sentenceIdentityText(body.Title.Sentences[0]) != want || doc.LayoutManifest.Pages[2].Slots[0].Fragments[0].End != len([]rune(want)) {
			t.Errorf("wrong title for %+v", tc)
		}
	}
}
