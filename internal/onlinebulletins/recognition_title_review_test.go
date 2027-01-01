package onlinebulletins

import (
	"fmt"
	"slices"
	"testing"
)

func checkTitleReview(t *testing.T, candidate DocumentCandidate, issues []ReviewIssue, wantTitle, wantSpeaker string, wantPage int, wantReview []int, verified bool) {
	t.Helper()
	if candidate.Document == nil {
		t.Fatal("missing candidate")
	}
	body := candidate.Document.Components[2].BodySection
	if privateBlockText(body.Title) != wantTitle || body.Title.Sentences[0].Source.Page != wantPage || len(body.Contributors) != 1 || privateBlockText(body.Contributors[0].Name) != wantSpeaker {
		t.Fatalf("title or attribution changed: title=%q page=%d contributors=%v", privateBlockText(body.Title), body.Title.Sentences[0].Source.Page, body.Contributors)
	}
	var reviewPages []int
	for _, issue := range issues {
		if issue.Code == "ambiguous_body_heading" && issue.BlockID == body.Title.ID && issue.Blocking {
			reviewPages = append(reviewPages, issue.SourcePage)
		}
	}
	if !slices.Equal(reviewPages, wantReview) {
		t.Errorf("review pages=%v want=%v", reviewPages, wantReview)
	}
	if verified && (ValidateReview(issues, nil) != nil) != (len(wantReview) > 0) {
		t.Errorf("empty review acceptance mismatch: issues=%v", issues)
	}
}

func TestMultipleSentenceTitleReview(t *testing.T) {
	for _, mark := range []string{"？", "！", "。", "："} {
		for _, sep := range []string{"~", "～", "〜"} {
			for _, visual := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/visual=%t", mark, sep, visual), func(t *testing.T) {
					heading := "好" + mark + "明天"
					var source GeometryDocument
					var pages []RecognitionPage
					var first, second []RecognitionResult
					if visual {
						source, pages, first = visualCrossTitleFixture(t, sep, false, true, true, "看見美"+heading+"。", Box{X: .14, Y: .08, Width: .079, Height: .02})
						first[2].Blocks[0].Text = heading
						second = slices.Clone(first)
						second[2].Blocks = slices.Clone(first[2].Blocks)
						second[2].Blocks[0].Box.X = .1405
					} else {
						source, pages, first, second = titleSegmentationFixture(t, sep, heading, true, true, 2, 2)
					}
					wantTitle, wantPage, wantReview := heading, 3, []int{2}
					if mark == "：" && !visual {
						wantTitle, wantPage, wantReview = "美"+heading, 2, nil
					}
					for _, proposal := range [][]RecognitionResult{first, second} {
						if !validMaterializedRecognition(pages[2], proposal[2]) {
							t.Fatal("invalid fixture", proposal[2])
						}
						candidate, issues, err := assembleRecognition(source, pages, proposal, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
						if err != nil {
							t.Fatal(err)
						}
						checkTitleReview(t, candidate, issues, wantTitle, "甲", wantPage, wantReview, false)
						if mark != "：" && len(candidate.Document.Components[2].BodySection.Title.Sentences) != 2 {
							t.Fatal("fixture did not produce two title sentences")
						}
					}
					verifyAttributionReads(t, source, pages, first, second, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkTitleReview(t, candidate, issues, wantTitle, "甲", wantPage, wantReview, true)
					})
					verifyAttributionReads(t, source, pages, second, first, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkTitleReview(t, candidate, issues, wantTitle, "甲", wantPage, wantReview, true)
					})
				})
			}
		}
	}
}

func visualTitleSpeakerFixture(t *testing.T, sep string, visual, partialTitle bool) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult) {
	t.Helper()
	var source GeometryDocument
	var full []RecognitionResult
	if visual {
		source, _, full = visualCrossTitleFixture(t, sep, partialTitle, false, true, "今天有盼望。", Box{X: .14, Y: .08, Width: .079, Height: .02})
	} else {
		source, _, full = splitTitleFixture(t, "body_paragraph", false, true, sep, true, .14, "今天有盼望。")
	}
	for i := range full[1].Blocks {
		if full[1].Blocks[i].Text == "美" {
			full[1].Blocks[i].Role, full[1].Blocks[i].Group = "body_paragraph", "article"
		}
	}
	page := &source.Pages[2]
	for i := range page.Texts {
		if page.Texts[i].Text == "甲" {
			page.Texts[i].Text, page.Texts[i].Box.Width = "甲乙", .04
		}
	}
	page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: "乙", Box: Box{X: .26, Y: .08, Width: .02, Height: .02}})
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	for i := range full[2].Blocks {
		b := &full[2].Blocks[i]
		for _, part := range pages[2].Native {
			if b.Role == "body_speaker" && part.Text == "甲乙" || b.Mode == "native" && b.Text == part.Text {
				b.Text, b.Box, b.SourceIDs = part.Text, part.Box, []string{part.ID}
			}
		}
	}
	partial := slices.Clone(full)
	partial[2].Blocks = slices.Clone(full[2].Blocks)
	speaker := &partial[2].Blocks[2]
	id := speaker.SourceIDs[0]
	speaker.SourceIDs, speaker.SourceRanges = []string{}, []RecognitionSourceRange{{ID: id, End: 1}}
	speaker.Text, speaker.Box, _ = recognitionNativeValue(pages[2], *speaker)
	omitted := RecognitionBlock{Role: "fixed_label", Group: "fixed", Mode: "native", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: id, Start: 1, End: 2}}}
	omitted.Text, omitted.Box, _ = recognitionNativeValue(pages[2], omitted)
	partial[2].Blocks = slices.Insert(partial[2].Blocks, 3, omitted)
	return source, pages, full, partial
}

func TestVisualTitleNativeSpeakerReview(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, mode := range []string{"visual", "visual-partial", "native"} {
			t.Run(sep+"/"+mode, func(t *testing.T) {
				source, pages, full, partial := visualTitleSpeakerFixture(t, sep, mode != "native", mode == "visual-partial")
				for i, proposal := range [][]RecognitionResult{full, partial} {
					if !validMaterializedRecognition(pages[2], proposal[2]) {
						t.Fatal("invalid speaker fixture", proposal[2])
					}
					wantSpeaker, wantReview := "甲乙", []int(nil)
					if i == 1 {
						wantSpeaker, wantReview = "甲", []int{3}
					}
					candidate, issues, err := assembleRecognition(source, pages, proposal, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
					if err != nil {
						t.Fatal(err)
					}
					checkTitleReview(t, candidate, issues, "好的明天", wantSpeaker, 3, wantReview, false)
					verifyAttributionReads(t, source, pages, proposal, proposal, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkTitleReview(t, candidate, issues, "好的明天", wantSpeaker, 3, wantReview, true)
					})
				}
				verifyPersistentDisagreement(t, pages[2], full[2], partial[2])
				for _, reverse := range []bool{false, true} {
					first, second := full, partial
					wantSpeaker, wantReview := "甲", []int{3}
					if reverse {
						first, second = second, first
						wantSpeaker, wantReview = "甲乙", nil
					}
					verifyAttributionReadSequence(t, source, pages, first, second, []int{2, 2, 4, 2, 2}, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkTitleReview(t, candidate, issues, "好的明天", wantSpeaker, 3, wantReview, true)
					})
				}
			})
		}
	}
}
