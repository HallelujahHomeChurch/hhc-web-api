package onlinebulletins

import (
	"strings"
	"testing"
)

func TestRestoreSplitTitleRequiresCorroboration(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, font, prose string
		occupied, fixed, want     bool
	}{
		{"recovered", "美 ", "DFKai-SB", "看見美好的明天。", false, false, true},
		{"occupied", "美 ", "DFKai-SB", "看見美好的明天。", true, false, false},
		{"fixed", "美 ", "DFKai-SB", "看見美好的明天。", false, true, false},
		{"broad fixed slot", "美 ", "DFKai-SB", "看見美好的明天。", false, true, false},
		{"multiple spans", "美 ", "DFKai-SB", "看見美好的明天。", false, false, false},
		{"no corroboration", "美 ", "DFKai-SB", "看見好的明天。", false, false, false},
		{"wrong font", "美 ", "Arial", "看見美好的明天。", false, false, false},
		{"wrong article", "美 ", "DFKai-SB", "看見美好的明天。", false, false, false},
		{"numeric title", "1 ", "DFKai-SB", "看見1好的明天。", false, false, false},
		{"conflicting page number slot", "1 ", "DFKai-SB", "看見1好的明天。", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prefix := GeometryText{Text: tc.prefix, FontFamily: tc.font, FontSize: 13, Box: Box{X: .14, Y: .89, Width: .03, Height: .02}}
			box := Box{X: .14, Y: .08, Width: .09, Height: .02}
			heading := GeometryText{Text: "好的明天～作者", FontFamily: "DFKai-SB", FontSize: 13, Box: box}
			first := Sentence{ID: "first", Source: &SourceLocation{Page: 3, StartsPDFPage: true, Box: box}, Spans: []Span{{Text: "好的明天", FontRole: "scripture"}}}
			if tc.name == "multiple spans" {
				first.Spans = []Span{{Text: "好", FontRole: "scripture"}, {Text: "的明天", FontRole: "body"}}
			}
			body := BodySection{
				Title:  Block{ID: "title", Sentences: []Sentence{first}},
				Blocks: []Block{{Sentences: []Sentence{{Spans: []Span{{Text: tc.prose}}}}}},
			}
			checksum := strings.Repeat("a", 64)
			componentID := templateID("body-", "3:article")
			doc := Document{SourceAssetChecksum: checksum, Components: []Component{{ID: componentID, BodySection: &body}}, LayoutManifest: LayoutManifest{RendererVersion: "v13", Pages: make([]LayoutPage, 5)}}
			doc.LayoutManifest.Pages[2].Slots = []Slot{{ID: "slot-title", ComponentID: componentID, BlockID: "title", SourceLine: true, Box: box, Fragments: []Fragment{{SentenceID: "first", End: 4}}}}
			if tc.occupied {
				doc.LayoutManifest.Pages[1].Slots = []Slot{{Box: prefix.Box}}
			}
			if tc.fixed {
				box := prefix.Box
				if tc.name == "broad fixed slot" {
					box.X = .10
					box.Width = .8
				}
				slot := FixedSlot{Box: box}
				if tc.name == "conflicting page number slot" {
					slot.Element, slot.SourcePosition = "pageNumber", true
				}
				doc.LayoutManifest.Pages[1].FixedSlots = []FixedSlot{slot}
			}
			source := GeometryDocument{SourceSHA256: checksum, Pages: make([]GeometryPage, 5)}
			for i := range source.Pages {
				source.Pages[i].Number, source.Pages[i].Width, source.Pages[i].Height = i+1, 612, 792
			}
			// The capture array need not be in visual reading order.
			earlier := GeometryText{Text: "已完段落。", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .14, Y: .60, Width: .4, Height: .02}}
			source.Pages[1].Texts = []GeometryText{earlier, prefix}
			if tc.name == "recovered" {
				source.Pages[1].Texts = []GeometryText{prefix, earlier}
			}
			source.Pages[2].Texts = []GeometryText{heading, {Text: tc.prose}}
			source.Pages[2].Frames = []GeometryFrame{{Element: "bodyHeadingFrame", Box: box}}
			source.Pages[1].Frames = []GeometryFrame{{Element: "bodyHeadingFrame", Box: prefix.Box}}
			inputs, results := make([]RecognitionPage, 5), make([]RecognitionResult, 5)
			inputs[1].Native = []RecognitionText{{ID: "p2-t1", Text: prefix.Text, Box: prefix.Box}}
			role := "fixed_label"
			if tc.occupied {
				role = "body_paragraph"
			}
			results[1].Blocks = []RecognitionBlock{{Role: role, Mode: "native", SourceIDs: []string{"p2-t1"}}}
			native := RecognitionText{ID: "p3-t1", Text: heading.Text, Box: box}
			for j := range []rune(native.Text) {
				width := box.Width / float64(len([]rune(native.Text)))
				native.Characters = append(native.Characters, Box{X: box.X + float64(j)*width, Y: box.Y, Width: width, Height: box.Height})
			}
			inputs[2].Native = []RecognitionText{native}
			for j, role := range []string{"body_title", "body_separator", "body_speaker"} {
				bounds := []int{0, 4, 5, 7}
				block := RecognitionBlock{Role: role, Mode: "native", Group: "article", SourceRanges: []RecognitionSourceRange{{ID: native.ID, Start: bounds[j], End: bounds[j+1]}}}
				if tc.name == "wrong article" {
					block.Group = "other"
				}
				block.Text, block.Box, _ = recognitionNativeValue(inputs[2], block)
				results[2].Blocks = append(results[2].Blocks, block)
			}
			issues := restoreSplitTitles(&doc, source, inputs, results)
			if (tc.name == "fixed" || tc.occupied) && len(issues) != 0 {
				t.Fatal("owned or unrelated fixed content became a heading issue", issues)
			}
			if (tc.name == "no corroboration" || tc.name == "multiple spans" || tc.name == "broad fixed slot" || tc.name == "numeric title" || tc.name == "conflicting page number slot" || tc.name == "wrong article") && (len(issues) != 1 || !issues[0].Blocking || issues[0].Code != "ambiguous_body_heading") {
				t.Fatal("missing review for ambiguous title", issues)
			}
			restoreSplitTitles(&doc, source, inputs, results)
			want := "好的明天"
			if tc.want {
				want = "美" + want
				slots := doc.LayoutManifest.Pages[1].Slots
				suffix := doc.LayoutManifest.Pages[2].Slots[0]
				if len(slots) != 1 || slots[0].Box != prefix.Box || len(slots[0].Fragments) != 1 || slots[0].Fragments[0] != (Fragment{SentenceID: "first", End: 1}) || suffix.Fragments[0].Start != 1 || suffix.ContinuationOf != slots[0].ID {
					t.Fatalf("prefix did not retain its physical page and native box: %v, %v", slots, suffix)
				}
			}
			if sentenceIdentityText(body.Title.Sentences[0]) != want || doc.LayoutManifest.Pages[2].Slots[0].Fragments[0].End != len([]rune(want)) {
				t.Errorf("wrong title for %+v", tc)
			}
		})
	}
}
