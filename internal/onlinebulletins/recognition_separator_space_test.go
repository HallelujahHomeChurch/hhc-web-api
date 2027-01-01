package onlinebulletins

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode"
)

func separatorSpaceFixture(t *testing.T, separator, space string, after bool, scenario string) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult) {
	t.Helper()
	source, _, full := completeAttributionFixture(t, separator, "two-full")
	page := &source.Pages[2]
	speakerSpace := ""
	if after {
		speakerSpace = space
	}
	for i := range page.Texts {
		part := &page.Texts[i]
		switch {
		case strings.HasPrefix(part.Text, "好的明天"):
			part.Text = "好的明天" + space + separator + speakerSpace + "林小明"
			part.Box.Width = .02 * float64(len([]rune(part.Text)))
		case part.Text == "看見美好的明天。":
			part.Text = "看見美好的明天 真好。"
			if scenario == "no-repeat" {
				part.Text = "看見美好的 明天 真好。"
			}
		}
	}
	page.Glyphs = nil
	for _, part := range page.Texts {
		if part.Box.Y != .08 {
			continue
		}
		for i, point := range []rune(part.Text) {
			if !unicode.IsSpace(point) {
				page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: part.Box.X + .02*float64(i), Y: part.Box.Y, Width: .02, Height: .02}})
			}
		}
	}
	if scenario == "no-prefix" {
		source.Pages[1].Texts = slices.DeleteFunc(source.Pages[1].Texts, func(part GeometryText) bool { return part.Text == "美" })
		source.Pages[1].Frames = slices.DeleteFunc(source.Pages[1].Frames, func(frame GeometryFrame) bool { return frame.Box.Y == .89 })
		full[1].Blocks = slices.DeleteFunc(full[1].Blocks, func(block RecognitionBlock) bool { return block.Text == "美" })
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	heading := &full[2].Blocks[0]
	heading.SourceRanges[0].End = 5
	divider := &full[2].Blocks[1]
	divider.SourceRanges[0].Start, divider.SourceRanges[0].End = 5, 6
	speaker := &full[2].Blocks[2]
	speaker.SourceRanges[0].Start = 6
	speaker.SourceRanges[0].End = 9 + len([]rune(speakerSpace))
	for i := range full[2].Blocks {
		b := &full[2].Blocks[i]
		if b.Role == "body_paragraph" && b.Group == "new-article" {
			ref := &b.SourceRanges[0]
			for _, part := range pages[2].Native {
				if part.ID == ref.ID {
					ref.End = len([]rune(part.Text))
				}
			}
		}
		b.Text, b.Box, _ = recognitionNativeValue(pages[2], *b)
	}
	skip := slices.Clone(full)
	skip[2].Blocks = slices.Clone(full[2].Blocks)
	for _, i := range []int{0, 2} {
		skip[2].Blocks[i].SourceRanges = slices.Clone(full[2].Blocks[i].SourceRanges)
	}
	skip[2].Blocks[0].SourceRanges[0].End = 4
	if after {
		skip[2].Blocks[2].SourceRanges[0].Start = 7
	}
	for _, i := range []int{0, 2} {
		b := &skip[2].Blocks[i]
		b.Text, b.Box, _ = recognitionNativeValue(pages[2], *b)
	}
	fullHash, fullOK := recognitionSemanticSHA256(pages[2], full[2])
	skipHash, skipOK := recognitionSemanticSHA256(pages[2], skip[2])
	if !fullOK || !skipOK || fullHash != skipHash {
		t.Fatal("equivalent boundary ownership differed", fullHash, skipHash)
	}
	return source, pages, full, skip
}

func TestSeparatorSpaceAudit(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			for _, after := range []bool{false, true} {
				for _, scenario := range []string{"no-prefix", "repeat", "no-repeat"} {
					t.Run(fmt.Sprintf("%s/%U/after=%t/%s", separator, []rune(space)[0], after, scenario), func(t *testing.T) {
						source, pages, full, skip := separatorSpaceFixture(t, separator, space, after, scenario)
						var firstDocument []byte
						var firstIssues []ReviewIssue
						for _, reverse := range []bool{false, true} {
							a, b := full, skip
							if reverse {
								a, b = b, a
							}
							verifyAttributionReads(t, source, pages, a, b, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
								title := candidate.Document.Components[2].BodySection.Title
								wantTitle, wantPage, wantReviewPage := "好的明天"+space, 3, 0
								if scenario == "repeat" {
									wantTitle, wantPage = "美"+wantTitle, 2
								} else if scenario == "no-repeat" {
									wantReviewPage = 2
								}
								var reviewPages []int
								for _, issue := range issues {
									if issue.Code == "ambiguous_body_heading" && issue.BlockID == title.ID && issue.Blocking {
										reviewPages = append(reviewPages, issue.SourcePage)
									}
								}
								wantReview := []int(nil)
								if wantReviewPage != 0 {
									wantReview = []int{wantReviewPage}
								}
								if privateBlockText(title) != wantTitle || title.Sentences[0].Source.Page != wantPage || !slices.Equal(reviewPages, wantReview) {
									t.Errorf("reverse=%t replay=%d title=%q source=%d review=%v want %q/%d/%v", reverse, replay, privateBlockText(title), title.Sentences[0].Source.Page, reviewPages, wantTitle, wantPage, wantReview)
								}
								body := candidate.Document.Components[2].BodySection
								wantSpeaker := "林小明"
								if after {
									wantSpeaker = space + wantSpeaker
								}
								if len(body.Contributors) != 1 || privateBlockText(body.Contributors[0].Name) != wantSpeaker {
									t.Error("raw speaker changed", body.Contributors)
								}
								raw, err := json.Marshal(candidate.Document)
								if err != nil {
									t.Fatal(err)
								}
								if firstDocument == nil {
									firstDocument, firstIssues = raw, slices.Clone(issues)
								} else if string(raw) != string(firstDocument) || !reflect.DeepEqual(issues, firstIssues) {
									t.Errorf("equivalent read order/cache produced different document or issues (reverse=%t replay=%d)", reverse, replay)
								}
							})
						}
					})
				}
			}
		}
	}
}

func TestSeparatorSpaceOwnership(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			t.Run(fmt.Sprintf("%s/%U", separator, []rune(space)[0]), func(t *testing.T) {
				source, pages, full, claimed := separatorSpaceFixture(t, separator, space, true, "repeat")
				divider := &claimed[2].Blocks[1]
				divider.SourceRanges = slices.Clone(divider.SourceRanges)
				divider.SourceRanges[0].Start, divider.SourceRanges[0].End = 4, 7
				divider.Text, divider.Box, _ = recognitionNativeValue(pages[2], *divider)
				var reference []byte
				for _, reverse := range []bool{false, true} {
					a, b := full, claimed
					if reverse {
						a, b = b, a
					}
					verifyAttributionReads(t, source, pages, a, b, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
						body := candidate.Document.Components[2].BodySection
						if privateBlockText(body.Title) != "美好的明天"+space || privateBlockText(body.Contributors[0].Name) != space+"林小明" || slices.ContainsFunc(issues, func(issue ReviewIssue) bool { return issue.BlockID == body.Title.ID && issue.Blocking }) {
							t.Errorf("reverse=%t replay=%d space ownership changed attribution: %q %v", reverse, replay, privateBlockText(body.Title), issues)
						}
						raw, _ := json.Marshal(candidate.Document)
						if reference == nil {
							reference = raw
						} else if string(raw) != string(reference) {
							t.Error("separator whitespace ownership changed rendered document")
						}
					})
				}

				_, _, _, missing := separatorSpaceFixture(t, separator, space, true, "repeat")
				title := &missing[2].Blocks[0]
				omitted := title.SourceRanges[0]
				omitted.Start = 3
				title.SourceRanges[0].End = 3
				missing[2].Blocks = append(missing[2].Blocks, RecognitionBlock{Role: "fixed_label", Group: "fixed", Mode: "native", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{omitted}})
				verifyAttributionReads(t, source, pages, missing, missing, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
					body := candidate.Document.Components[2].BodySection
					blocked := slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
						return issue.BlockID == body.Title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking && issue.SourcePage == 3
					})
					if privateBlockText(body.Title) != "好的明" || !blocked {
						t.Errorf("replay=%d omitted visible title scalar was accepted: %q %v", replay, privateBlockText(body.Title), issues)
					}
				})
			})
		}
	}
}
