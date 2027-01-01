package onlinebulletins

import (
	"fmt"
	"slices"
	"testing"
)

func omittedAttributionFixture(t *testing.T, separator, mode, scenario string) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult) {
	t.Helper()
	source, pages, full, partial := visualTitleSpeakerFixture(t, separator, mode != "native", mode == "visual-partial")
	if scenario == "merged-omitted" || scenario == "no-attribution" {
		page := &source.Pages[2]
		page.Texts = slices.DeleteFunc(page.Texts, func(part GeometryText) bool { return part.Text == separator || part.Text == "甲乙" })
		if scenario == "merged-omitted" {
			page.Texts = append(page.Texts, GeometryText{Text: separator + "甲乙", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .22, Y: .08, Width: .06, Height: .02}})
		} else {
			page.Glyphs = slices.DeleteFunc(page.Glyphs, func(g GeometryGlyph) bool { return g.Box.Y == .08 && g.Box.X >= .22 })
		}
		var err error
		pages, err = PrepareRecognitionPages(source, recognitionRasters(t, 5))
		if err != nil {
			t.Fatal(err)
		}
		blocks := full[2].Blocks
		for i, block := range blocks {
			if i == 1 || i == 2 {
				continue
			}
			for _, part := range pages[2].Native {
				if block.Mode == "native" && part.Text == block.Text || block.Mode == "visual" && mode == "visual-partial" && part.Text == "天" {
					blocks[i].SourceIDs = []string{part.ID}
				}
			}
		}
		if scenario == "merged-omitted" {
			for _, part := range pages[2].Native {
				if part.Text != separator+"甲乙" {
					continue
				}
				for i, ref := range []RecognitionSourceRange{{ID: part.ID, End: 1}, {ID: part.ID, Start: 1, End: 3}} {
					b := &blocks[i+1]
					b.SourceIDs, b.SourceRanges = []string{}, []RecognitionSourceRange{ref}
					b.Text, b.Box, _ = recognitionNativeValue(pages[2], *b)
				}
			}
		} else {
			full[2].Blocks = slices.Delete(blocks, 1, 3)
		}
	}
	proposal := slices.Clone(full)
	proposal[2].Blocks = slices.Clone(full[2].Blocks)
	switch scenario {
	case "split-omitted":
		for _, i := range []int{1, 2} {
			proposal[2].Blocks[i].Role, proposal[2].Blocks[i].Group = "fixed_label", "fixed"
		}
	case "merged-omitted":
		id := full[2].Blocks[1].SourceRanges[0].ID
		whole := RecognitionBlock{Role: "fixed_label", Group: "fixed", Mode: "native", SourceIDs: []string{id}}
		whole.Text, whole.Box, _ = recognitionNativeValue(pages[2], whole)
		proposal[2].Blocks = slices.Replace(proposal[2].Blocks, 1, 3, whole)
	case "separator-omitted-partial":
		proposal[2].Blocks = slices.Clone(partial[2].Blocks)
		proposal[2].Blocks[1].Role, proposal[2].Blocks[1].Group = "fixed_label", "fixed"
	}
	return source, pages, full, proposal
}

func checkOmittedAttribution(t *testing.T, candidate DocumentCandidate, issues []ReviewIssue, wantSpeaker string, wantReview, verified bool) {
	t.Helper()
	if candidate.Document == nil {
		t.Fatal("missing document")
	}
	body := candidate.Document.Components[2].BodySection
	if privateBlockText(body.Title) != "好的明天" || body.Title.Sentences[0].Source.Page != 3 {
		t.Fatal("title was guessed or moved", body.Title)
	}
	if wantSpeaker == "" && len(body.Contributors) != 0 || wantSpeaker != "" && (len(body.Contributors) != 1 || privateBlockText(body.Contributors[0].Name) != wantSpeaker) {
		t.Fatal("speaker was guessed or changed", body.Contributors)
	}
	var reviewPages []int
	for _, issue := range issues {
		if issue.Code == "ambiguous_body_heading" && issue.BlockID == body.Title.ID && issue.Blocking {
			reviewPages = append(reviewPages, issue.SourcePage)
		}
	}
	var expected []int
	if wantReview {
		expected = []int{3}
	}
	if !slices.Equal(reviewPages, expected) {
		t.Errorf("review pages=%v want=%v", reviewPages, expected)
	}
	if verified && (ValidateReview(issues, nil) != nil) != wantReview {
		t.Errorf("empty acceptance mismatch: issues=%v", issues)
	}
}

func TestAuditOmitted(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, mode := range []string{"visual", "visual-partial", "native"} {
			for _, scenario := range []string{"split-omitted", "merged-omitted", "separator-omitted-partial", "full", "no-attribution"} {
				t.Run(fmt.Sprintf("%s/%s/%s", sep, mode, scenario), func(t *testing.T) {
					source, pages, full, proposal := omittedAttributionFixture(t, sep, mode, scenario)
					if !validMaterializedRecognition(pages[2], proposal[2]) || !validMaterializedRecognition(pages[2], full[2]) {
						t.Fatal("invalid fixture", full[2], proposal[2])
					}
					wantReview := scenario != "full" && scenario != "no-attribution"
					wantSpeaker := ""
					if scenario == "full" {
						wantSpeaker = "甲乙"
					} else if scenario == "separator-omitted-partial" {
						wantSpeaker = "甲"
					}
					candidate, issues, err := assembleRecognition(source, pages, proposal, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
					if err != nil {
						t.Fatal(err)
					}
					checkOmittedAttribution(t, candidate, issues, wantSpeaker, wantReview, false)
					verifyAttributionReads(t, source, pages, proposal, proposal, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkOmittedAttribution(t, candidate, issues, wantSpeaker, wantReview, true)
					})
					if wantReview {
						verifyPersistentDisagreement(t, pages[2], full[2], proposal[2])
						verifyAttributionReadSequence(t, source, pages, full, proposal, []int{2, 2, 4, 2, 2}, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
							checkOmittedAttribution(t, candidate, issues, wantSpeaker, true, true)
						})
						verifyAttributionReadSequence(t, source, pages, proposal, full, []int{2, 2, 4, 2, 2}, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
							checkOmittedAttribution(t, candidate, issues, "甲乙", false, true)
						})
					}
				})
			}
		}
	}
}

func TestVisualAttributionSourceControls(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, scenario := range []string{"different-row", "distant-column", "other-frame", "word-before-separator", "edge-no-glyphs", "edge-space-no-glyphs"} {
			t.Run(sep+"/"+scenario, func(t *testing.T) {
				source, _, _, proposal := omittedAttributionFixture(t, sep, "visual", "no-attribution")
				page := &source.Pages[2]
				part := GeometryText{Text: sep + "甲乙", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .22, Y: .08, Width: .06, Height: .02}}
				wantReview := false
				switch scenario {
				case "different-row":
					part.Box.Y = .13
				case "distant-column":
					part.Box.X = .55
				case "other-frame":
					page.Frames = append(page.Frames, GeometryFrame{Element: "bodyHeadingFrame", Box: Box{X: .55, Y: .08, Width: .08, Height: .02}})
					part.Box.X = .63
				case "word-before-separator":
					part.Text = "甲" + sep + "乙"
				case "edge-no-glyphs":
					wantReview = true
				case "edge-space-no-glyphs":
					part.Text, part.Box.Width = "\u3000"+part.Text, .08
					wantReview = true
				}
				page.Texts = append(page.Texts, part)
				if !wantReview {
					for i, point := range []rune(part.Text) {
						page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: part.Box.X + .02*float64(i), Y: part.Box.Y, Width: .02, Height: .02}})
					}
				}
				pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
				if err != nil {
					t.Fatal(err)
				}
				for _, native := range pages[2].Native {
					if native.Text == part.Text {
						proposal[2].Blocks = append(proposal[2].Blocks, RecognitionBlock{Role: "fixed_label", Group: "fixed", Mode: "native", SourceIDs: []string{native.ID}, Text: native.Text, Box: native.Box})
					} else if native.Text == proposal[2].Blocks[1].Text {
						proposal[2].Blocks[1].SourceIDs = []string{native.ID}
					}
				}
				nearby := slices.Clone(proposal)
				nearby[2].Blocks = slices.Clone(proposal[2].Blocks)
				nearby[2].Blocks[0].Box.X = .1405
				for _, reverse := range []bool{false, true} {
					first, second := proposal, nearby
					if reverse {
						first, second = second, first
					}
					verifyAttributionReads(t, source, pages, first, second, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkOmittedAttribution(t, candidate, issues, "", wantReview, true)
					})
				}
			})
		}
	}
}

func TestVisualAttributionFrameAssociationRequiresAgreement(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		t.Run(sep, func(t *testing.T) {
			source, pages, _, near := omittedAttributionFixture(t, sep, "visual", "split-omitted")
			for _, y := range []float64{.103, .16} {
				far := slices.Clone(near)
				far[2].Blocks = slices.Clone(near[2].Blocks)
				far[2].Blocks[0].Box.Y = y
				// The measured source row or an unexplained source frame still requires review.
				for _, reverse := range []bool{false, true} {
					first, second := near, far
					if reverse {
						first, second = second, first
					}
					verifyAttributionReads(t, source, pages, first, second, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkOmittedAttribution(t, candidate, issues, "", true, true)
					})
				}
			}
		})
	}
}

func TestVisualAttributionCannotBorrowOtherSeparator(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		t.Run(sep, func(t *testing.T) {
			source, _, _, proposal := omittedAttributionFixture(t, sep, "visual", "split-omitted")
			page := &source.Pages[2]
			part := GeometryText{Text: sep + "丙丁", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .55, Y: .08, Width: .06, Height: .02}}
			page.Texts = append(page.Texts, part)
			for i, point := range []rune(part.Text) {
				page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: part.Box.X + .02*float64(i), Y: part.Box.Y, Width: .02, Height: .02}})
			}
			pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
			if err != nil {
				t.Fatal(err)
			}
			for _, native := range pages[2].Native {
				for i := range proposal[2].Blocks {
					b := &proposal[2].Blocks[i]
					if b.Mode == "native" && b.Text == native.Text {
						b.SourceIDs = []string{native.ID}
					}
				}
				if native.Text != part.Text {
					continue
				}
				var falseAttribution []RecognitionBlock
				for i, role := range []string{"body_separator", "body_speaker"} {
					ref := RecognitionSourceRange{ID: native.ID, Start: i, End: 1}
					if i == 1 {
						ref.End = 3
					}
					b := RecognitionBlock{Role: role, Group: "new-article", Mode: "native", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{ref}}
					b.Text, b.Box, _ = recognitionNativeValue(pages[2], b)
					falseAttribution = append(falseAttribution, b)
				}
				proposal[2].Blocks = slices.Insert(proposal[2].Blocks, 1, falseAttribution...)
			}
			verifyAttributionReads(t, source, pages, proposal, proposal, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
				checkOmittedAttribution(t, candidate, issues, "丙丁", true, true)
			})
		})
	}
}
