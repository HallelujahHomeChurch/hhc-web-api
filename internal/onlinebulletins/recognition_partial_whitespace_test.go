package onlinebulletins

import (
	"fmt"
	"slices"
	"testing"
)

func partialWhitespaceFixture(t *testing.T, separator, space string, sameID bool) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult) {
	t.Helper()
	var source GeometryDocument
	var pages []RecognitionPage
	var lower []RecognitionResult
	if sameID {
		source, pages, _, lower, _, _ = proseSegmentationFixture(t, separator, space+space, false, false, false)
		lower[2].Blocks[3].SourceRanges[1].Start = 4
	} else {
		source, pages, _, lower, _ = crossRunFixture(t, separator, space+space, false, false, false)
	}
	paragraph := &lower[2].Blocks[3]
	paragraph.Text, paragraph.Box, _ = recognitionNativeValue(pages[2], *paragraph)
	upper := slices.Clone(lower)
	upper[2].Blocks = slices.Clone(lower[2].Blocks)
	block := &upper[2].Blocks[3]
	block.SourceRanges = slices.Clone(block.SourceRanges)
	block.SourceRanges[0].End = 3
	block.Text, block.Box, _ = recognitionNativeValue(pages[2], *block)
	owner := RecognitionBlock{Role: "fixed_label", Mode: "visual", Group: "fixed", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: block.SourceRanges[0].ID, Start: 3, End: 4}}}
	lower[2].Blocks = append(lower[2].Blocks, owner)
	upper[2].Blocks = append(upper[2].Blocks, owner)
	return source, pages, lower, upper
}

func testPartialWhitespace(t *testing.T, sameID bool) {
	t.Helper()
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			t.Run(fmt.Sprintf("%s/%U", separator, []rune(space)[0]), func(t *testing.T) {
				source, pages, lower, upper := partialWhitespaceFixture(t, separator, space, sameID)
				checkProseSegmentation(t, source, pages, lower, upper, "IN"+space+"ME", "好的明天", 3)
			})
		}
	}
}

func TestReplayPartial(t *testing.T) {
	testPartialWhitespace(t, false)
}

func TestSamePartial(t *testing.T) {
	testPartialWhitespace(t, true)
}

func TestPartialWhitespaceFromRight(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			t.Run(fmt.Sprintf("%s/%U", separator, []rune(space)[0]), func(t *testing.T) {
				source, pages, lower, upper := partialWhitespaceFixture(t, separator, space, true)
				id := lower[2].Blocks[3].SourceRanges[0].ID
				for _, proposal := range [][]RecognitionResult{lower, upper} {
					proposal[2].Blocks[len(proposal[2].Blocks)-1].SourceRanges = []RecognitionSourceRange{{ID: id, Start: 2, End: 3}}
				}
				b := &upper[2].Blocks[3]
				b.SourceRanges[0].End, b.SourceRanges[1].Start = 2, 3
				b.Text, b.Box, _ = recognitionNativeValue(pages[2], *b)
				checkProseSegmentation(t, source, pages, lower, upper, "IN"+space+"ME", "好的明天", 3)
			})
		}
	}
}

func TestUnresolvedNativeBoundaryDisagreement(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		t.Run(separator, func(t *testing.T) {
			source, pages, _, lower, _, _ := proseSegmentationFixture(t, separator, " X ", false, false, false)
			block := &lower[2].Blocks[3]
			id := block.SourceRanges[0].ID
			block.SourceRanges[1].Start = 5
			block.Text, block.Box, _ = recognitionNativeValue(pages[2], *block)
			upper := slices.Clone(lower)
			upper[2].Blocks = slices.Clone(lower[2].Blocks)
			b := &upper[2].Blocks[3]
			b.SourceRanges = slices.Clone(b.SourceRanges)
			b.SourceRanges[0].End, b.SourceRanges[1].Start = 3, 4
			b.Text, b.Box, _ = recognitionNativeValue(pages[2], *b)
			other := RecognitionBlock{Role: "fixed_label", Group: "fixed", Mode: "native", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: id, Start: 3, End: 4}}}
			other.Text, other.Box, _ = recognitionNativeValue(pages[2], other)
			lower[2].Blocks = append(lower[2].Blocks, other)
			upper[2].Blocks = append(upper[2].Blocks, other)
			for _, proposal := range [][]RecognitionResult{lower, upper} {
				candidate, _, err := assembleRecognition(source, pages, proposal, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
				if err != nil || privateBlockText(candidate.Document.Components[2].BodySection.Blocks[0]) != proposal[2].Blocks[3].Text {
					t.Fatal("visible ownership gap was crossed", err)
				}
			}
			verifyPersistentDisagreement(t, pages[2], lower[2], upper[2])
		})
	}
}

func TestAttributionWhitespaceOwnedElsewhere(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		t.Run(separator, func(t *testing.T) {
			source, pages, full, skip := separatorSpaceFixture(t, separator, " ", true, "no-prefix")
			id := skip[2].Blocks[0].SourceRanges[0].ID
			skip[2].Blocks = append(skip[2].Blocks, RecognitionBlock{Role: "fixed_label", Group: "fixed", Mode: "visual", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: id, Start: 4, End: 5}, {ID: id, Start: 6, End: 7}}})
			candidate, _, err := assembleRecognition(source, pages, skip, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
			if err != nil {
				t.Fatal(err)
			}
			body := candidate.Document.Components[2].BodySection
			if privateBlockText(body.Title) != "好的明天" || privateBlockText(body.Contributors[0].Name) != "林小明" {
				t.Fatal("unrelated role's delimiter whitespaces were borrowed")
			}
			verifyPersistentDisagreement(t, pages[2], full[2], skip[2])
		})
	}
}
