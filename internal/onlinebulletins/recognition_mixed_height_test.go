package onlinebulletins

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode"
)

func mixedHeightFixture(t *testing.T, sep string, x, y float64, single bool, assignment string) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	prefixRole := "body_editor"
	if single {
		prefixRole = "fixed_label"
	}
	source, _, results := splitTitleFixture(t, prefixRole, single, true, sep, false, .14)
	for i := range source.Pages[1].Texts {
		part := &source.Pages[1].Texts[i]
		if part.Text == "美" {
			part.FontSize = 18
		}
	}
	page := &source.Pages[2]
	page.Texts[0].Text = "好的明天" + sep
	page.Texts[0].FontSize = 18
	page.Texts[0].Box.Width, page.Texts[0].Box.Height = .10, .03
	page.Frames[0].Box.Height = .03
	first, second, width, secondWidth := "林小明", " 王子文", .06, .06
	if single {
		first, second, width, secondWidth = "林", "小明", .02, .04
	}
	page.Texts = append(page.Texts,
		GeometryText{Text: first, FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .24, Y: .08, Width: width, Height: .02}},
		GeometryText{Text: second, FontFamily: "MingLiU", FontSize: 12, Box: Box{X: x, Y: y, Width: secondWidth, Height: .02}},
	)
	page.Glyphs = nil
	for _, part := range page.Texts {
		if part.Box.Y >= .2 {
			continue
		}
		glyphX := part.Box.X
		for _, point := range part.Text {
			if unicode.IsSpace(point) {
				continue
			}
			page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: glyphX, Y: part.Box.Y, Width: .02, Height: part.Box.Height}})
			glyphX += .02
		}
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	results[2].Blocks = nil
	var headingRef, separatorRef, firstRef, secondRef, proseRef RecognitionSourceRange
	for _, part := range pages[2].Native {
		ref := RecognitionSourceRange{ID: part.ID, End: len([]rune(part.Text))}
		switch part.Text {
		case "好的明天" + sep:
			headingRef, separatorRef = ref, ref
			headingRef.End, separatorRef.Start = 4, 4
		case first:
			firstRef = ref
		case second:
			secondRef = ref
		default:
			proseRef = ref
		}
	}
	add := func(role, group string, refs ...RecognitionSourceRange) {
		block := RecognitionBlock{Role: role, Group: group, Mode: "native", SourceIDs: []string{}, SourceRanges: refs}
		if role == "body_title" {
			block.SectionKind = "reflection"
		}
		var ok bool
		block.Text, block.Box, ok = recognitionNativeValue(pages[2], block)
		if !ok {
			t.Fatal("invalid mixed height source references", refs)
		}
		results[2].Blocks = append(results[2].Blocks, block)
	}
	add("body_title", "new-article", headingRef)
	add("body_separator", "new-article", separatorRef)
	if single && assignment == "complete" {
		add("body_speaker", "new-article", firstRef, secondRef)
	} else {
		add("body_speaker", "new-article", firstRef)
		switch assignment {
		case "complete":
			add("body_speaker", "new-article", secondRef)
		case "fixed-role":
			add("fixed_label", "new-article", secondRef)
		case "fixed-group":
			add("fixed_label", "fixed", secondRef)
		}
	}
	add("body_paragraph", "new-article", proseRef)
	return source, pages, results
}

func testMixedHeightAttribution(t *testing.T, single bool) {
	t.Helper()
	xs := []float64{.320, .330}
	if single {
		xs = []float64{.260, .263}
	}
	for _, sep := range []string{"~", "～", "〜"} {
		for _, x := range xs {
			for _, y := range []float64{.08, .092, .096} {
				for _, assignment := range []string{"complete", "fixed-role", "fixed-group"} {
					t.Run(fmt.Sprintf("%s/%.3f/%.3f/%s", sep, x, y, assignment), func(t *testing.T) {
						source, pages, results := mixedHeightFixture(t, sep, x, y, single, assignment)
						sameLine := y != .096
						complete := assignment == "complete"
						wantReview := sameLine != complete || complete && !single && x > .322
						wantTitle := "好的明天"
						if single && !wantReview {
							wantTitle = "美好的明天"
						}
						wantNames := []string{"林小明"}
						if single && !complete {
							wantNames = []string{"林"}
						} else if !single && complete {
							wantNames = []string{"林小明", "王子文"}
						}
						verifyAttributionReads(t, source, pages, results, results, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
							body := candidate.Document.Components[2].BodySection
							blocked := slices.ContainsFunc(issues, func(i ReviewIssue) bool {
								return i.Code == "ambiguous_body_heading" && i.BlockID == body.Title.ID && i.Blocking
							})
							if got := privateBlockText(body.Title); got != wantTitle || blocked != wantReview {
								t.Errorf("replay=%d title=%q review=%t want=%q/%t issues=%v", replay, got, blocked, wantTitle, wantReview, issues)
							}
							var names []string
							for _, c := range body.Contributors {
								names = append(names, strings.TrimSpace(privateBlockText(c.Name)))
							}
							if !slices.Equal(names, wantNames) {
								t.Errorf("source speakers changed: %v want %v", names, wantNames)
							}
						})
					})
				}
			}
		}
	}
}

func TestSingleNameMixed(t *testing.T)    { testMixedHeightAttribution(t, true) }
func TestMixedHeightMatched(t *testing.T) { testMixedHeightAttribution(t, false) }

func TestNeighborLeadingSpacePreserved(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/reverse=%t", sep, reverse), func(t *testing.T) {
				source, pages, full, skip := neighborOwnershipFixture(t, sep, .330, true)
				if reverse {
					full, skip = skip, full
				}
				verifyAttributionReads(t, source, pages, full, skip, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
					first := candidate.Document.Components[2].BodySection
					second := candidate.Document.Components[3].BodySection
					if privateBlockText(first.Title) != "美好的明天" || privateBlockText(second.Title) != " 盼望新生" {
						t.Errorf("replay=%d native title whitespace differs: %q / %q", replay, privateBlockText(first.Title), privateBlockText(second.Title))
					}
				})
			})
		}
	}
}
