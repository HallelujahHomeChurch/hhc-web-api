package onlinebulletins

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Both recognition proposals own the same visible scalars; only the leading
// printed blank is optionally included in the second title's source range.
func neighborOwnershipFixture(t *testing.T, sep string, x float64, prefix bool) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult) {
	t.Helper()
	source, _, results := completeAttributionFixture(t, sep, "two-full")
	if !prefix {
		previous := &source.Pages[1]
		for _, part := range previous.Texts {
			if part.Text == "美" {
				previous.Frames = slices.DeleteFunc(previous.Frames, func(frame GeometryFrame) bool { return frame.Box == part.Box })
			}
		}
		previous.Texts = slices.DeleteFunc(previous.Texts, func(part GeometryText) bool { return part.Text == "美" })
		results[1].Blocks = slices.DeleteFunc(results[1].Blocks, func(b RecognitionBlock) bool { return b.Text == "美" })
	}
	page := &source.Pages[2]
	for i := range page.Texts {
		part := &page.Texts[i]
		if strings.HasPrefix(part.Text, "盼望新生") {
			part.Text = " " + part.Text
			part.Box.X = x
		}
	}
	for i := 8; i < len(page.Glyphs); i++ {
		page.Glyphs[i].Box.X = x + .02*float64(i-8)
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	titleIndex := -1
	for i := range results[2].Blocks {
		b := &results[2].Blocks[i]
		if b.Group == "second-article" && (b.Role == "body_title" || b.Role == "body_separator" || b.Role == "body_speaker") {
			ref := &b.SourceRanges[0]
			ref.End++
			if b.Role == "body_title" {
				titleIndex = i
			} else {
				ref.Start++
			}
			b.Text, b.Box, _ = recognitionNativeValue(pages[2], *b)
		}
	}
	if titleIndex < 0 {
		t.Fatal("second title absent")
	}
	skip := slices.Clone(results)
	skip[2].Blocks = slices.Clone(skip[2].Blocks)
	b := &skip[2].Blocks[titleIndex]
	b.SourceRanges = slices.Clone(b.SourceRanges)
	b.SourceRanges[0].Start++
	b.Text, b.Box, _ = recognitionNativeValue(pages[2], *b)
	fullHash, fullOK := recognitionSemanticSHA256(pages[2], results[2])
	skipHash, skipOK := recognitionSemanticSHA256(pages[2], skip[2])
	if !fullOK || !skipOK || fullHash != skipHash {
		t.Fatalf("equivalent visible ownership differed: %t %t %s %s", fullOK, skipOK, fullHash, skipHash)
	}
	return source, pages, results, skip
}

func verifyNeighborArticles(t *testing.T, source GeometryDocument, pages []RecognitionPage, firstRead, secondRead []RecognitionResult, firstTitle, secondTitle string, firstReview, secondReview bool) {
	t.Helper()
	verifyAttributionReads(t, source, pages, firstRead, secondRead, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
		for i, want := range []struct {
			title, speaker string
			review         bool
		}{{firstTitle, "林小明", firstReview}, {secondTitle, "王子文", secondReview}} {
			body := candidate.Document.Components[2+i].BodySection
			blocked := slices.ContainsFunc(issues, func(i ReviewIssue) bool {
				return i.Code == "ambiguous_body_heading" && i.BlockID == body.Title.ID && i.Blocking
			})
			got := privateBlockText(body.Title)
			if i == 1 {
				got = strings.TrimSpace(got)
			}
			if got != want.title || blocked != want.review {
				t.Errorf("replay=%d article=%d title=%q review=%t want=%q/%t issues=%v", replay, i, got, blocked, want.title, want.review, issues)
			}
			if len(body.Contributors) != 1 || strings.TrimSpace(privateBlockText(body.Contributors[0].Name)) != want.speaker {
				t.Errorf("speaker ownership changed: %v", body.Contributors)
			}
		}
	})
}

func testNeighborOwnership(t *testing.T, prefix bool) {
	t.Helper()
	for _, sep := range []string{"~", "～", "〜"} {
		for _, x := range []float64{.320, .330, .55} {
			for _, order := range []string{"full-full", "full-skip", "skip-full"} {
				t.Run(fmt.Sprintf("%s/%.3f/%s", sep, x, order), func(t *testing.T) {
					source, pages, full, skip := neighborOwnershipFixture(t, sep, x, prefix)
					first, second := full, full
					switch order {
					case "full-skip":
						second = skip
					case "skip-full":
						first = skip
					}
					wantTitle := "好的明天"
					if prefix {
						wantTitle = "美好的明天"
					}
					verifyNeighborArticles(t, source, pages, first, second, wantTitle, "盼望新生", false, false)
				})
			}
		}
	}
}

func TestNeighborOwnership(t *testing.T) { testNeighborOwnership(t, true) }
func TestNeighborNoPrefix(t *testing.T)  { testNeighborOwnership(t, false) }

func TestNeighborMissingVisiblePrefix(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		t.Run(sep, func(t *testing.T) {
			source, pages, _, skipped := neighborOwnershipFixture(t, sep, .330, true)
			for i := range skipped[2].Blocks {
				b := &skipped[2].Blocks[i]
				if b.Role != "body_title" || b.Group != "second-article" {
					continue
				}
				missing := b.SourceRanges[0]
				missing.End = missing.Start + 1
				b.SourceRanges[0].Start++
				skip := RecognitionBlock{Role: "fixed_label", Mode: "native", Group: "fixed", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{missing}}
				skipped[2].Blocks = append(skipped[2].Blocks, skip)
				break
			}
			verifyNeighborArticles(t, source, pages, skipped, skipped, "好的明天", "望新生", true, true)
		})
	}
}

func TestLocalMargin(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, representation := range []string{"cross-printed-separate", "cross-printed-trailing-separate"} {
			for _, x := range []float64{.330, .45, .50, .55} {
				for _, y := range []float64{.08, .089, .096, .099} {
					t.Run(fmt.Sprintf("%s/%s/%.3f/%.3f", sep, representation, x, y), func(t *testing.T) {
						source, _, results := speakerGeometryFixture(t, sep, representation, .14, x, 0)
						page := &source.Pages[2]
						for i := range page.Texts {
							part := &page.Texts[i]
							if strings.TrimSpace(part.Text) == "王子文" {
								part.Text = strings.ReplaceAll(part.Text, "王子文", "欄目字")
								part.Box.Y = y
							}
						}
						for i, point := range []rune("欄目字") {
							page.Glyphs[8+i].Text = string(point)
							page.Glyphs[8+i].Box.Y = y
						}
						pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
						if err != nil {
							t.Fatal(err)
						}
						results[2].Blocks[3].Role, results[2].Blocks[3].Group = "fixed_label", "fixed"
						verifySpeakerGeometryResult(t, source, pages, results, []string{"林小明"}, true, x == .330 && y <= .089)
					})
				}
			}
		}
	}
}
