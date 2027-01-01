package onlinebulletins

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"unicode"
)

func crossRunFixture(t *testing.T, separator, space string, lead, chinese, prefix bool) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult, string) {
	t.Helper()
	heading := "好的明天"
	if prefix {
		heading = "好的" + space + "明天"
	}
	source, _, whole, _ := titleSegmentationFixture(t, separator, heading, prefix, prefix, 1, 1)
	page := &source.Pages[2]
	left, right := "IN", "ME"
	if chinese {
		left, right = "看見美好的", "明天。"
	}
	leftEnd := len([]rune(left))
	if lead {
		right = space + right
	} else {
		left += space
	}
	a, b := page.Texts[1], page.Texts[1]
	a.Text, a.Box = left, Box{X: .14, Y: .2, Width: .02 * float64(len([]rune(left))), Height: .02}
	b.Text, b.Box = right, Box{X: a.Box.X + a.Box.Width, Y: .2, Width: .02 * float64(len([]rune(right))), Height: .02}
	page.Texts = []GeometryText{page.Texts[0], a, b}
	for _, part := range []GeometryText{a, b} {
		for i, point := range []rune(part.Text) {
			if !unicode.IsSpace(point) {
				page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: part.Box.X + .02*float64(i), Y: part.Box.Y, Width: .02, Height: part.Box.Height}})
			}
		}
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	var aID, bID string
	for _, part := range pages[2].Native {
		switch part.Text {
		case left:
			aID = part.ID
		case right:
			bID = part.ID
		}
	}
	if aID == "" || bID == "" {
		t.Fatal("adjacent native runs absent", pages[2].Native)
	}
	block := &whole[2].Blocks[3]
	block.SourceIDs = []string{aID, bID}
	block.Text, block.Box, _ = recognitionNativeValue(pages[2], *block)
	split := slices.Clone(whole)
	split[2].Blocks = slices.Clone(whole[2].Blocks)
	block = &split[2].Blocks[3]
	rightStart := 0
	if lead {
		rightStart = 1
	}
	block.SourceIDs = []string{}
	block.SourceRanges = []RecognitionSourceRange{{ID: aID, End: leftEnd}, {ID: bID, Start: rightStart, End: len([]rune(right))}}
	block.Text, block.Box, _ = recognitionNativeValue(pages[2], *block)
	return source, pages, whole, split, left + right
}

func testIndependentCross(t *testing.T, lead, chinese bool) {
	t.Helper()
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			t.Run(fmt.Sprintf("%s/%U", separator, []rune(space)[0]), func(t *testing.T) {
				source, pages, whole, split, prose := crossRunFixture(t, separator, space, lead, chinese, false)
				checkProseSegmentation(t, source, pages, whole, split, prose, "好的明天", 3)
			})
		}
	}
}

func TestIndependentCross(t *testing.T) {
	testIndependentCross(t, false, false)
}
func TestIndependentLead(t *testing.T) {
	testIndependentCross(t, true, false)
}
func TestIndependentChinese(t *testing.T) {
	for _, lead := range []bool{false, true} {
		t.Run(fmt.Sprintf("lead=%t", lead), func(t *testing.T) {
			testIndependentCross(t, lead, true)
		})
	}
}

func verifyPersistentDisagreement(t *testing.T, input RecognitionPage, a, b RecognitionResult) {
	t.Helper()
	firstSHA, firstOK := recognitionSemanticSHA256(input, a)
	secondSHA, secondOK := recognitionSemanticSHA256(input, b)
	if !firstOK || !secondOK || !validMaterializedRecognition(input, a) || !validMaterializedRecognition(input, b) {
		t.Fatal("both disputed proposals must independently validate")
	}
	if firstSHA == secondSHA {
		t.Error("disputed recognition inventories treated as equivalent")
	}
	for _, reverse := range []bool{false, true} {
		first, second := a, b
		if reverse {
			first, second = second, first
		}
		calls := 0
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			proposal := first
			if calls == 2 || calls == 3 {
				proposal = second
			}
			proposal.Blocks = slices.Clone(proposal.Blocks)
			for i := range proposal.Blocks {
				if proposal.Blocks[i].Mode == "native" {
					proposal.Blocks[i].Text, proposal.Blocks[i].Box = "", Box{}
				}
			}
			response := recognitionResponse(proposal)
			response["model"] = RecognitionDeployment
			json.NewEncoder(w).Encode(response)
		}))
		client, err := NewAzureExtractor(server.URL, RecognitionDeployment, "key", "", server.Client())
		if err != nil {
			server.Close()
			t.Fatal(err)
		}
		verified := false
		var saved RecognitionCheckpoint
		record := func(phase string, result RecognitionResult, usage, total RecognitionUsage, code string) error {
			verified = verified || phase == "verified"
			saved = RecognitionCheckpoint{Page: input.Page, Phase: phase, Result: result, Usage: usage, TotalUsage: total, ErrorCode: code}
			return nil
		}
		result, usage, err := client.RecognizeVerifiedPage(t.Context(), input, record)
		if err == nil || result.SemanticSHA256 != "" || verified || calls != 4 || usage.Requests != 4 || saved.ErrorCode != "recognition_failed" {
			t.Errorf("reverse=%t sustained disagreement verified or exceeded budget: calls=%d usage=%d phase=%s err=%v", reverse, calls, usage.Requests, saved.Phase, err)
		}
		before := calls
		if _, _, err := client.resumeVerifiedPage(t.Context(), input, &saved, record, nil); err == nil || calls != before {
			t.Errorf("reverse=%t rejected receipt was not fenced: %d -> %d err=%v", reverse, before, calls, err)
		}
		server.Close()
	}
}

func TestIndependentOwner(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			t.Run(fmt.Sprintf("%s/%U", separator, []rune(space)[0]), func(t *testing.T) {
				source, pages, whole, split, _ := crossRunFixture(t, separator, space, false, false, false)
				ref := split[2].Blocks[3].SourceRanges[0]
				ref.Start, ref.End = 2, 3
				split[2].Blocks = append(split[2].Blocks, RecognitionBlock{Role: "fixed_label", Group: "fixed", Mode: "visual", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{ref}})
				candidate, _, err := assembleRecognition(source, pages, split, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
				if err != nil || privateBlockText(candidate.Document.Components[2].BodySection.Blocks[0]) != "INME" {
					t.Fatal("another role's space was absorbed", err)
				}
				verifyPersistentDisagreement(t, pages[2], whole[2], split[2])
			})
		}
	}
}

func TestIndependentBlocks(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			t.Run(fmt.Sprintf("%s/%U", separator, []rune(space)[0]), func(t *testing.T) {
				source, pages, whole, split, _, _ := proseSegmentationFixture(t, separator, space, false, false, false)
				raw := split[2].Blocks[3]
				first, second := raw, raw
				first.SourceRanges = []RecognitionSourceRange{raw.SourceRanges[0]}
				second.SourceRanges = []RecognitionSourceRange{raw.SourceRanges[1]}
				first.Text, first.Box, _ = recognitionNativeValue(pages[2], first)
				second.Text, second.Box, _ = recognitionNativeValue(pages[2], second)
				split[2].Blocks = append(split[2].Blocks[:3], first, second)
				candidate, _, err := assembleRecognition(source, pages, split, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
				if err != nil || len(candidate.Document.Components[2].BodySection.Blocks) != 2 {
					t.Fatal("separate paragraphs were merged", err)
				}
				verifyPersistentDisagreement(t, pages[2], whole[2], split[2])
			})
		}
	}
}

func TestIndependentCrossKeepsStrictHeadingProof(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			t.Run(fmt.Sprintf("%s/%U", separator, []rune(space)[0]), func(t *testing.T) {
				source, pages, whole, split, _ := crossRunFixture(t, separator, space, false, true, true)
				// The exact repetition is spread across two original native runs.
				// Retaining their spaces must not relax the existing restoration proof.
				checkTitleSegmentation(t, source, pages, whole, split, "好的"+space+"明天", 3, 2)
			})
		}
	}
}

func TestIndependentRunEdgeWhitespace(t *testing.T) {
	for _, space := range []string{" ", "\u3000", "\u00a0"} {
		for _, sides := range []string{"left", "right", "both"} {
			t.Run(fmt.Sprintf("%U/%s", []rune(space)[0], sides), func(t *testing.T) {
				source, _, whole, _, _, _ := proseSegmentationFixture(t, "～", space, false, false, false)
				part := &source.Pages[2].Texts[1]
				left, right := "", ""
				if sides != "right" {
					left = space
				}
				if sides != "left" {
					right = space
				}
				part.Text = left + "INME" + right
				part.Box.Width = .02 * float64(len([]rune(part.Text)))
				source.Pages[2].Glyphs = slices.DeleteFunc(source.Pages[2].Glyphs, func(g GeometryGlyph) bool { return g.Box.Y == .2 })
				for i, point := range []rune(part.Text) {
					if !unicode.IsSpace(point) {
						source.Pages[2].Glyphs = append(source.Pages[2].Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: part.Box.X + .02*float64(i), Y: part.Box.Y, Width: .02, Height: part.Box.Height}})
					}
				}
				pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
				if err != nil {
					t.Fatal(err)
				}
				block := &whole[2].Blocks[3]
				block.Text, block.Box, _ = recognitionNativeValue(pages[2], *block)
				split := slices.Clone(whole)
				split[2].Blocks = slices.Clone(whole[2].Blocks)
				block = &split[2].Blocks[3]
				id := block.SourceIDs[0]
				block.SourceIDs = []string{}
				block.SourceRanges = []RecognitionSourceRange{{ID: id, Start: len([]rune(left)), End: len([]rune(left)) + 4}}
				block.Text, block.Box, _ = recognitionNativeValue(pages[2], *block)
				checkProseSegmentation(t, source, pages, whole, split, part.Text, "好的明天", 3)
			})
		}
	}
}

func TestIndependentCrossRejectsMissingGlyphProof(t *testing.T) {
	for _, lead := range []bool{false, true} {
		t.Run(fmt.Sprintf("lead=%t", lead), func(t *testing.T) {
			source, _, whole, split, _ := crossRunFixture(t, "～", "\u3000", lead, false, false)
			source.Pages[2].Glyphs = slices.DeleteFunc(source.Pages[2].Glyphs, func(g GeometryGlyph) bool { return g.Box.Y == .2 })
			pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
			if err != nil || !validMaterializedRecognition(pages[2], whole[2]) {
				t.Fatal("whole source runs must remain valid", err)
			}
			if validMaterializedRecognition(pages[2], split[2]) {
				t.Fatal("partial native range missing glyph proof accepted")
			}
			if _, _, err := assembleRecognition(source, pages, split, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13"); err == nil {
				t.Fatal("edge normalization bypassed original source proof")
			}
		})
	}
}
