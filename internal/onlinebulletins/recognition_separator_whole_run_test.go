package onlinebulletins

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"unicode"
)

func independentSeparatorFixture(t *testing.T, separator, left, right string, glyphs, ranges, prefix bool) (GeometryDocument, []RecognitionPage, []RecognitionResult, Box) {
	t.Helper()
	source, _, results := splitTitleFixture(t, "fixed_label", true, true, separator, true, .14)
	if !prefix {
		source.Pages[1].Texts = slices.DeleteFunc(source.Pages[1].Texts, func(part GeometryText) bool { return part.Text == "美" })
		source.Pages[1].Frames = slices.DeleteFunc(source.Pages[1].Frames, func(frame GeometryFrame) bool { return frame.Box.Y == .89 })
		results[1].Blocks = slices.DeleteFunc(results[1].Blocks, func(block RecognitionBlock) bool { return block.Text == "美" })
	}
	page := &source.Pages[2]
	divider := &page.Texts[1]
	divider.Text = left + separator + right
	divider.Box.Width = .02 * float64(len([]rune(divider.Text)))
	speaker := &page.Texts[2]
	speaker.Text = "林小明"
	speaker.Box.X, speaker.Box.Width = divider.Box.X+divider.Box.Width, .06
	page.Glyphs = nil
	for _, part := range page.Texts {
		if part.Box.Y != .08 || part.Text == divider.Text && !glyphs {
			continue
		}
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
	results[2].Blocks = nil
	wantBox := divider.Box
	for _, part := range pages[2].Native {
		role := "body_paragraph"
		sectionKind := ""
		switch part.Text {
		case "好的明天":
			role, sectionKind = "body_title", "reflection"
			if len(part.Characters) != 4 {
				t.Fatal("title glyphs absent")
			}
		case divider.Text:
			role = "body_separator"
			if glyphs {
				if len(part.Characters) != len([]rune(part.Text)) {
					t.Fatal("separator glyph missing")
				}
				if left != "" || right != "" {
					wantBox = part.Characters[len([]rune(left))]
				}
			} else if len(part.Characters) != 0 {
				t.Fatal("separator unexpectedly has glyphs")
			}
		case "林小明":
			role = "body_speaker"
			if len(part.Characters) != 3 {
				t.Fatal("speaker glyphs absent")
			}
		}
		block := RecognitionBlock{Role: role, SectionKind: sectionKind, Mode: "native", Group: "new-article", SourceIDs: []string{part.ID}, Text: part.Text, Box: part.Box}
		if role == "body_separator" && ranges {
			block.SourceIDs = []string{}
			block.SourceRanges = []RecognitionSourceRange{{ID: part.ID, End: len([]rune(part.Text))}}
		}
		results[2].Blocks = append(results[2].Blocks, block)
	}
	if !validMaterializedRecognition(pages[2], results[2]) {
		t.Fatal("fixture must already completely own the separator")
	}
	return source, pages, results, wantBox
}

func checkIndependentSeparator(t *testing.T, source GeometryDocument, pages []RecognitionPage, results []RecognitionResult, wantBox Box, reviewPage int) {
	t.Helper()
	check := func(candidate DocumentCandidate, issues []ReviewIssue) {
		t.Helper()
		component := candidate.Document.Components[2]
		body := component.BodySection
		if privateBlockText(body.Title) != "好的明天" || body.Title.Sentences[0].Source.Page != 3 || len(body.Contributors) != 1 || privateBlockText(body.Contributors[0].Name) != "林小明" {
			t.Errorf("unexpected heading restoration: %q %+v", privateBlockText(body.Title), body.Contributors)
		}
		var reviewPages []int
		for _, issue := range issues {
			if issue.Code == "ambiguous_body_heading" && issue.BlockID == body.Title.ID && issue.Blocking {
				reviewPages = append(reviewPages, issue.SourcePage)
			}
		}
		var wantReview []int
		if reviewPage != 0 {
			wantReview = []int{reviewPage}
		}
		if !slices.Equal(reviewPages, wantReview) {
			t.Errorf("heading review pages=%v want=%v", reviewPages, wantReview)
		}
		var boxes []Box
		for _, slot := range candidate.Document.LayoutManifest.Pages[2].FixedSlots {
			if slot.Element == "speakerSeparator" && slot.ID == "fixed-"+component.ID+"-speakerSeparator" {
				boxes = append(boxes, slot.Box)
			}
		}
		if len(boxes) != 1 || boxes[0] != wantBox {
			t.Errorf("separator boxes=%+v want=%+v", boxes, wantBox)
		}
		if !reflect.DeepEqual(candidate.Evidence.Pages[2].Texts, source.Pages[2].Texts) {
			t.Error("original native text or run box changed")
		}
	}
	direct, directIssues, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
	if err != nil {
		t.Errorf("direct assembly: %v", err)
	} else {
		check(direct, directIssues)
	}
	verifyAttributionReads(t, source, pages, results, results, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
		check(candidate, issues)
		if direct.Document != nil {
			a, _ := json.Marshal(direct.Document)
			b, _ := json.Marshal(candidate.Document)
			if string(a) != string(b) || !slices.Equal(directIssues, issues) {
				t.Errorf("replay=%d differs from direct assembly", replay)
			}
		}
	})
}

func testIndependentSeparatorOwnership(t *testing.T, ranges bool) {
	t.Helper()
	for _, separator := range []string{"~", "～", "〜"} {
		spaces := []struct{ left, right string }{{"", ""}}
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			spaces = append(spaces, struct{ left, right string }{space, ""}, struct{ left, right string }{"", space}, struct{ left, right string }{space, space})
		}
		for _, spacing := range spaces {
			for _, glyphs := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%U-%U/glyphs=%t", separator, []rune(spacing.left), []rune(spacing.right), glyphs), func(t *testing.T) {
					source, pages, results, wantBox := independentSeparatorFixture(t, separator, spacing.left, spacing.right, glyphs, ranges, true)
					reviewPage := 2
					if !glyphs && (spacing.left != "" || spacing.right != "") {
						reviewPage = 3
					}
					checkIndependentSeparator(t, source, pages, results, wantBox, reviewPage)
				})
			}
		}
	}
}

func TestSepID(t *testing.T) {
	testIndependentSeparatorOwnership(t, false)
}

func TestSepRange(t *testing.T) {
	testIndependentSeparatorOwnership(t, true)
}

func TestIndependentSeparatorWithoutPrefix(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, glyphs := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/glyphs=%t", separator, glyphs), func(t *testing.T) {
				source, pages, results, wantBox := independentSeparatorFixture(t, separator, " ", " ", glyphs, true, false)
				reviewPage := 0
				if !glyphs {
					reviewPage = 3
				}
				checkIndependentSeparator(t, source, pages, results, wantBox, reviewPage)
			})
		}
	}
}

func TestIndependentSeparatorPartialRangeWithoutGlyphs(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		t.Run(separator, func(t *testing.T) {
			source, pages, results, _ := independentSeparatorFixture(t, separator, "\u3000", "\u00a0", false, true, false)
			block := &results[2].Blocks[1]
			for _, interval := range [][2]int{{1, 2}, {0, 2}, {1, 3}} {
				block.SourceRanges[0].Start, block.SourceRanges[0].End = interval[0], interval[1]
				if _, ok := nativeSeparatorRange(pages[2], *block); ok {
					t.Fatalf("partial separator %v widened to a whole run", interval)
				}
				if _, ok := recognitionBlockParts(pages[2], *block); ok {
					t.Fatal("partial source range obtained geometry without glyphs")
				}
				if _, _, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13"); err == nil {
					t.Fatal("partial source range bypassed assembly validation")
				}
			}
		})
	}
}
