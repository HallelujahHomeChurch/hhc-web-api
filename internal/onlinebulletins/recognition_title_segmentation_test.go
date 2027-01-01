package onlinebulletins

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode"
)

func titleSegmentationFixture(t *testing.T, separator, heading string, prefix, repeat bool, leftEnd, rightStart int) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult) {
	t.Helper()
	prose := "今天有盼望。"
	if repeat {
		prose = "看見美" + heading + "。"
	}
	source, _, whole := splitTitleFixture(t, "fixed_label", true, true, separator, false, .14, prose)
	if !prefix {
		source.Pages[1].Texts = slices.DeleteFunc(source.Pages[1].Texts, func(part GeometryText) bool { return part.Text == "美" })
		source.Pages[1].Frames = slices.DeleteFunc(source.Pages[1].Frames, func(frame GeometryFrame) bool { return frame.Box.Y == .89 })
		whole[1].Blocks = slices.DeleteFunc(whole[1].Blocks, func(block RecognitionBlock) bool { return block.Text == "美" })
	}
	page := &source.Pages[2]
	titleEnd := len([]rune(heading))
	page.Texts[0].Text = heading + separator + "甲"
	page.Texts[0].Box.Width = .02 * float64(titleEnd+2)
	page.Frames[0].Box.Width = .02 * float64(titleEnd)
	page.Glyphs = nil
	for i, point := range []rune(page.Texts[0].Text) {
		if !unicode.IsSpace(point) {
			page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: .14 + .02*float64(i), Y: .08, Width: .02, Height: .02}})
		}
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	bounds := []int{0, titleEnd, titleEnd + 1, titleEnd + 2}
	for i := 0; i < 3; i++ {
		b := &whole[2].Blocks[i]
		b.SourceRanges[0].Start, b.SourceRanges[0].End = bounds[i], bounds[i+1]
		b.Text, b.Box, _ = recognitionNativeValue(pages[2], *b)
	}
	split := slices.Clone(whole)
	split[2].Blocks = slices.Clone(whole[2].Blocks)
	title := &split[2].Blocks[0]
	id := title.SourceRanges[0].ID
	title.SourceRanges = []RecognitionSourceRange{{ID: id, End: leftEnd}, {ID: id, Start: rightStart, End: titleEnd}}
	title.Text, title.Box, _ = recognitionNativeValue(pages[2], *title)
	return source, pages, whole, split
}

func checkTitleSegmentation(t *testing.T, source GeometryDocument, pages []RecognitionPage, whole, split []RecognitionResult, wantTitle string, wantPage, reviewPage int) {
	t.Helper()
	a, aOK := recognitionSemanticSHA256(pages[2], whole[2])
	b, bOK := recognitionSemanticSHA256(pages[2], split[2])
	if !aOK || !bOK || a != b || !validMaterializedRecognition(pages[2], whole[2]) || !validMaterializedRecognition(pages[2], split[2]) {
		t.Fatal("equivalent title partitions must be independently valid", a, b, whole[2], split[2])
	}
	before, _ := json.Marshal(split)
	var reference []byte
	var referenceIssues []ReviewIssue
	check := func(label string, candidate DocumentCandidate, issues []ReviewIssue) {
		t.Helper()
		title := candidate.Document.Components[2].BodySection.Title
		var reviewPages []int
		for _, issue := range issues {
			if issue.Code == "ambiguous_body_heading" && issue.BlockID == title.ID && issue.Blocking {
				reviewPages = append(reviewPages, issue.SourcePage)
			}
		}
		var wantReview []int
		if reviewPage != 0 {
			wantReview = []int{reviewPage}
		}
		if privateBlockText(title) != wantTitle || title.Sentences[0].Source.Page != wantPage || !slices.Equal(reviewPages, wantReview) {
			t.Errorf("%s title=%q source=%d review=%v want=%q/%d/%v", label, privateBlockText(title), title.Sentences[0].Source.Page, reviewPages, wantTitle, wantPage, wantReview)
		}
		raw, err := json.Marshal(candidate.Document)
		if err != nil {
			t.Fatal(err)
		}
		if reference == nil {
			reference, referenceIssues = raw, slices.Clone(issues)
		} else if string(raw) != string(reference) || !slices.Equal(issues, referenceIssues) {
			t.Errorf("%s document or review changed for equivalent ranges", label)
		}
	}
	for _, proposal := range []struct {
		name    string
		results []RecognitionResult
	}{{"whole", whole}, {"split", split}} {
		candidate, issues, err := assembleRecognition(source, pages, proposal.results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
		if err != nil {
			t.Errorf("direct %s assembly: %v", proposal.name, err)
		} else {
			check("direct "+proposal.name, candidate, issues)
		}
	}
	for _, reverse := range []bool{false, true} {
		first, second := whole, split
		if reverse {
			first, second = second, first
		}
		verifyAttributionReads(t, source, pages, first, second, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
			check(fmt.Sprintf("reverse=%t replay=%d", reverse, replay), candidate, issues)
		})
	}
	after, _ := json.Marshal(split)
	if string(before) != string(after) {
		t.Fatal("original recognition evidence was mutated during assembly")
	}
}

func TestProbeWithoutPrefix(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			t.Run(fmt.Sprintf("%s/%U", separator, []rune(space)[0]), func(t *testing.T) {
				heading := "IN" + space + "ME"
				source, pages, whole, split := titleSegmentationFixture(t, separator, heading, false, false, 2, 3)
				checkTitleSegmentation(t, source, pages, whole, split, heading, 3, 0)
			})
		}
	}
}

func TestProbeTitle(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			for _, repeat := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%U/repeat=%t", separator, []rune(space)[0], repeat), func(t *testing.T) {
					heading := "好的" + space + "明天"
					source, pages, whole, split := titleSegmentationFixture(t, separator, heading, true, repeat, 2, 3)
					wantTitle, wantPage, reviewPage := heading, 3, 2
					if repeat {
						wantTitle, wantPage, reviewPage = "美"+heading, 2, 0
					}
					checkTitleSegmentation(t, source, pages, whole, split, wantTitle, wantPage, reviewPage)
				})
			}
		}
	}
}

func TestProbeClean(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for k := 1; k < 4; k++ {
			t.Run(fmt.Sprintf("%s/%d", separator, k), func(t *testing.T) {
				source, pages, whole, split := titleSegmentationFixture(t, separator, "好的明天", true, true, k, k)
				checkTitleSegmentation(t, source, pages, whole, split, "美好的明天", 2, 0)
			})
		}
	}
}

func TestTitleSegmentationRejectsMissingVisibleScalar(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			for _, heading := range []string{"IN" + space + "ME", "好的" + space + "明天"} {
				t.Run(fmt.Sprintf("%s/%U/%s", separator, []rune(space)[0], strings.TrimSpace(heading)), func(t *testing.T) {
					source, pages, _, missing := titleSegmentationFixture(t, separator, heading, true, true, 1, 3)
					if validMaterializedRecognition(pages[2], missing[2]) {
						t.Fatal("missing visible title scalar accepted")
					}
					if _, _, err := assembleRecognition(source, pages, missing, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13"); err == nil {
						t.Fatal("missing visible title scalar assembled")
					}
				})
			}
		}
	}
}

func TestTitleSegmentationPreservesOtherSourceOwnership(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, claimedVisible := range []bool{false, true} {
			for _, prefix := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/visible=%t/prefix=%t", separator, claimedVisible, prefix), func(t *testing.T) {
					leftEnd := 2
					if claimedVisible {
						leftEnd = 1
					}
					source, pages, whole, split := titleSegmentationFixture(t, separator, "好的 明天", prefix, true, leftEnd, 3)
					title := split[2].Blocks[0]
					claim := RecognitionBlock{Group: "other-role", Role: "fixed_label", Mode: "visual", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: title.SourceRanges[0].ID, Start: 2, End: 3}}}
					if claimedVisible {
						claim.Mode = "native"
						claim.SourceRanges[0].Start, claim.SourceRanges[0].End = 1, 2
						claim.Text, claim.Box, _ = recognitionNativeValue(pages[2], claim)
					}
					split[2].Blocks = append(split[2].Blocks, claim)
					if !validMaterializedRecognition(pages[2], split[2]) {
						t.Fatal("different role must own the original gap")
					}
					a, aOK := recognitionSemanticSHA256(pages[2], whole[2])
					b, bOK := recognitionSemanticSHA256(pages[2], split[2])
					if !aOK || !bOK || a == b {
						t.Fatal("another role's claim was treated as equivalent to the complete title")
					}
					canonical, ok := coalesceNativeTextRanges(pages[2], split[2])
					if !ok || !slices.Equal(canonical.Blocks[0].SourceRanges, title.SourceRanges) || canonical.Blocks[0].Text != title.Text {
						t.Fatal("title merged across another role's claim")
					}
					check := func(candidate DocumentCandidate, issues []ReviewIssue) {
						t.Helper()
						actual := candidate.Document.Components[2].BodySection.Title
						if privateBlockText(actual) != title.Text || actual.Sentences[0].Source.Page != 3 {
							t.Fatal("title restoration crossed another role's claim")
						}
						if !slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
							return issue.BlockID == actual.ID && issue.Blocking && issue.Code == "ambiguous_body_heading" && issue.SourcePage == 3
						}) {
							t.Fatal("title gap owned by another role cleared review")
						}
					}
					candidate, issues, err := assembleRecognition(source, pages, split, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
					if err != nil {
						t.Fatal(err)
					}
					check(candidate, issues)
					verifyAttributionReads(t, source, pages, split, split, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						check(candidate, issues)
					})
				})
			}
		}
	}
}

func TestTitleSegmentationRejectsMissingGlyphProof(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		t.Run(separator, func(t *testing.T) {
			source, _, whole, _ := independentSeparatorFixture(t, separator, "", "", true, false, false)
			source.Pages[2].Glyphs = slices.DeleteFunc(source.Pages[2].Glyphs, func(glyph GeometryGlyph) bool {
				return glyph.Box.X < .22
			})
			pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
			if err != nil {
				t.Fatal(err)
			}
			title := &whole[2].Blocks[0]
			if !validMaterializedRecognition(pages[2], whole[2]) || len(title.SourceIDs) != 1 {
				t.Fatal("whole title with original run box should still be valid")
			}
			id := title.SourceIDs[0]
			title.SourceIDs = []string{}
			title.SourceRanges = []RecognitionSourceRange{{ID: id, End: 2}, {ID: id, Start: 2, End: 4}}
			if validMaterializedRecognition(pages[2], whole[2]) {
				t.Fatal("partial title ranges lacking glyph evidence accepted before assembly")
			}
			if _, _, err := assembleRecognition(source, pages, whole, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13"); err == nil {
				t.Fatal("coalescing bypassed missing glyph evidence")
			}
		})
	}
}
