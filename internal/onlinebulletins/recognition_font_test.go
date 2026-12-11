package onlinebulletins

import (
	"reflect"
	"testing"
)

func TestRecognitionGlyphFallbackPreservesTextAndSize(t *testing.T) {
	coverage := FontCoverage{"body": {{'A', 'Z'}}, "scripture": {{'稣', '稣'}}}
	size := 14.0
	span := Span{Text: "A稣稣B", FontRole: "body", FontSize: &size}
	runs, ok := coverage.glyphRuns(span)
	want := []Span{{Text: "A", FontRole: "body", FontSize: &size}, {Text: "稣稣", FontRole: "scripture", FontSize: &size}, {Text: "B", FontRole: "body", FontSize: &size}}
	if !ok || !reflect.DeepEqual(runs, want) {
		t.Fatalf("unexpected fallback: %+v", runs)
	}
	for _, role := range []string{"body", "symbol"} {
		original := Span{Text: "字", FontRole: role}
		runs, ok = coverage.glyphRuns(original)
		if ok || !reflect.DeepEqual(runs, []Span{original}) {
			t.Fatal("unsupported glyph must remain available for review")
		}
	}
}

func TestV13ChecksDisplayedScriptureFaceWithoutLosingEmphasis(t *testing.T) {
	coverage := FontCoverage{"body": {{'龦', '龦'}}, "emphasis": {{'龦', '龦'}}, "scripture": {{'為', '為'}}}
	for _, tc := range []struct {
		name             string
		weekly, explicit bool
		spans            []Span
		missing          bool
	}{
		{"weekly-body", true, false, []Span{{Text: "龦", FontRole: "body"}}, true},
		{"weekly-reference", true, false, []Span{{Text: "龦", FontRole: "reference"}}, true},
		{"explicit-bold-supported", false, true, []Span{{Text: "為", FontRole: "emphasis"}}, false},
		{"explicit-bold-missing", false, true, []Span{{Text: "龦", FontRole: "emphasis"}}, true},
		{"inferred-bold", false, false, []Span{{Text: "為", FontRole: "scripture"}, {Text: "龦", FontRole: "emphasis"}}, true},
		{"fallback-must-not-create-quotation", false, false, []Span{{Text: "為", FontRole: "body"}, {Text: "龦", FontRole: "emphasis"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block := Block{ID: "p", ScriptureQuote: tc.explicit, Sentences: []Sentence{{ID: "s", Spans: tc.spans}}}
			doc := Document{LayoutManifest: LayoutManifest{RendererVersion: "v13"}}
			if tc.weekly {
				doc.Components = []Component{{Type: "cover", Cover: &Cover{WeeklyVerses: []Block{block}}}}
			} else {
				doc.Components = []Component{{Type: "bodySection", BodySection: &BodySection{Blocks: []Block{block}}}}
			}
			issues := coverage.apply(&doc)
			if (len(issues) > 0) != tc.missing || len(issues) > 0 && !issues[0].Blocking {
				t.Fatalf("unexpected glyph review: %+v", issues)
			}
			var got Block
			if tc.weekly {
				got = doc.Components[0].Cover.WeeklyVerses[0]
			} else {
				got = doc.Components[0].BodySection.Blocks[0]
			}
			if !reflect.DeepEqual(got.Sentences[0].Spans, tc.spans) {
				t.Fatal("source typography changed", got.Sentences[0].Spans)
			}
		})
	}
}
