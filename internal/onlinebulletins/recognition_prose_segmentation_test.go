package onlinebulletins

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"unicode"
)

func proseSegmentationFixture(t *testing.T, separator, space string, prefix, useRange, contiguous bool) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult, string, string) {
	t.Helper()
	heading := "好的明天"
	prose := "IN" + space + "ME"
	leftEnd, rightStart := 2, 3
	if prefix {
		heading = "好的" + space + "明天"
		prose = "看見美" + heading + "。"
		leftEnd, rightStart = 5, 6
	}
	if contiguous {
		rightStart = leftEnd
	}
	source, _, whole, _ := titleSegmentationFixture(t, separator, heading, prefix, prefix, 1, 1)
	page := &source.Pages[2]
	part := &page.Texts[1]
	part.Text = prose
	part.Box = Box{X: .14, Y: .2, Width: .02 * float64(len([]rune(prose))), Height: .02}
	for i, point := range []rune(prose) {
		if !unicode.IsSpace(point) {
			page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: part.Box.X + .02*float64(i), Y: part.Box.Y, Width: .02, Height: part.Box.Height}})
		}
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	paragraph := &whole[2].Blocks[3]
	if paragraph.Role != "body_paragraph" || len(paragraph.SourceIDs) != 1 {
		t.Fatal("expected one native prose run")
	}
	id := paragraph.SourceIDs[0]
	if useRange {
		paragraph.SourceIDs = []string{}
		paragraph.SourceRanges = []RecognitionSourceRange{{ID: id, End: len([]rune(prose))}}
	}
	paragraph.Text, paragraph.Box, _ = recognitionNativeValue(pages[2], *paragraph)
	split := slices.Clone(whole)
	split[2].Blocks = slices.Clone(whole[2].Blocks)
	paragraph = &split[2].Blocks[3]
	paragraph.SourceIDs = []string{}
	paragraph.SourceRanges = []RecognitionSourceRange{{ID: id, End: leftEnd}, {ID: id, Start: rightStart, End: len([]rune(prose))}}
	paragraph.Text, paragraph.Box, _ = recognitionNativeValue(pages[2], *paragraph)
	wantTitle := heading
	if prefix {
		wantTitle = "美" + heading
	}
	return source, pages, whole, split, prose, wantTitle
}

func checkProseSegmentation(t *testing.T, source GeometryDocument, pages []RecognitionPage, whole, split []RecognitionResult, wantProse, wantTitle string, titlePage int) {
	t.Helper()
	a, aOK := recognitionSemanticSHA256(pages[2], whole[2])
	b, bOK := recognitionSemanticSHA256(pages[2], split[2])
	if !aOK || !bOK || a != b || !validMaterializedRecognition(pages[2], whole[2]) || !validMaterializedRecognition(pages[2], split[2]) {
		t.Fatal("expected independently valid equivalent prose ownership", a, b)
	}
	before, _ := json.Marshal(split)
	var reference []byte
	var referenceIssues []ReviewIssue
	check := func(label string, candidate DocumentCandidate, issues []ReviewIssue) {
		t.Helper()
		body := candidate.Document.Components[2].BodySection
		if len(body.Blocks) != 1 || privateBlockText(body.Blocks[0]) != wantProse {
			t.Errorf("%s prose changed: got %+v want %q", label, body.Blocks, wantProse)
		}
		blocked := slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
			return issue.BlockID == body.Title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
		})
		if privateBlockText(body.Title) != wantTitle || body.Title.Sentences[0].Source.Page != titlePage || blocked {
			t.Errorf("%s title=%q page=%d review=%t want=%q/%d/false", label, privateBlockText(body.Title), body.Title.Sentences[0].Source.Page, blocked, wantTitle, titlePage)
		}
		raw, err := json.Marshal(candidate.Document)
		if err != nil {
			t.Fatal(err)
		}
		if reference == nil {
			reference, referenceIssues = raw, slices.Clone(issues)
		} else if string(raw) != string(reference) || !slices.Equal(issues, referenceIssues) {
			t.Errorf("%s document, source box or review differed", label)
		}
	}
	for _, proposal := range []struct {
		name    string
		results []RecognitionResult
	}{{"whole", whole}, {"split", split}} {
		candidate, issues, err := assembleRecognition(source, pages, proposal.results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
		if err != nil {
			t.Errorf("direct %s: %v", proposal.name, err)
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
		t.Fatal("original recognition result mutated")
	}
}

func testAuditProseOnly(t *testing.T, useRange bool) {
	t.Helper()
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			for _, contiguous := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%U/contiguous=%t", separator, []rune(space)[0], contiguous), func(t *testing.T) {
					source, pages, whole, split, prose, title := proseSegmentationFixture(t, separator, space, false, useRange, contiguous)
					checkProseSegmentation(t, source, pages, whole, split, prose, title, 3)
				})
			}
		}
	}
}

func TestAuditProseOnly(t *testing.T) {
	testAuditProseOnly(t, false)
}

func TestProseWholeRange(t *testing.T) {
	testAuditProseOnly(t, true)
}

func TestAuditProse(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			t.Run(fmt.Sprintf("%s/%U", separator, []rune(space)[0]), func(t *testing.T) {
				source, pages, whole, split, prose, title := proseSegmentationFixture(t, separator, space, true, false, false)
				checkProseSegmentation(t, source, pages, whole, split, prose, title, 2)
			})
		}
	}
}

// Exercise the common native-range path for every editable text role.
func TestRetainedNativeRolePartitions(t *testing.T) {
	roles := []string{
		"cover_welcome", "cover_worship", "cover_work", "cover_word", "cover_verse",
		"body_title", "body_subtitle", "body_topic", "body_quote", "body_paragraph", "body_speaker",
		"hymn_title", "hymn_number", "hymn_source", "hymn_verse", "hymn_chorus", "hymn_bridge",
		"back_summary", "announcement", "prayer",
	}
	part := RecognitionText{ID: "p3-t1", Text: "IN ME", Box: Box{X: .14, Y: .2, Width: .11, Height: .02}, Characters: []Box{
		{X: .14, Y: .2, Width: .02, Height: .02}, {X: .16, Y: .2, Width: .02, Height: .02}, {},
		{X: .20, Y: .2, Width: .02, Height: .02}, {X: .22, Y: .2, Width: .02, Height: .02},
	}}
	page := RecognitionPage{Page: 3, Native: []RecognitionText{part}}
	for _, role := range roles {
		for _, rightStart := range []int{2, 3} {
			t.Run(fmt.Sprintf("%s/start=%d", role, rightStart), func(t *testing.T) {
				block := RecognitionBlock{Role: role, Group: "article", Mode: "native", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: part.ID, End: 2}, {ID: part.ID, Start: rightStart, End: 5}}}
				if role == "body_title" {
					block.SectionKind = "reflection"
				}
				block.Text, block.Box, _ = recognitionNativeValue(page, block)
				result := RecognitionResult{Page: page.Page, Blocks: []RecognitionBlock{block}, UnassignedIDs: []string{}}
				if !validMaterializedRecognition(page, result) {
					t.Fatal("invalid source fixture")
				}
				canonical, ok := coalesceNativeTextRanges(page, result)
				wantRefs := []RecognitionSourceRange{{ID: part.ID, End: 5}}
				got := canonical.Blocks[0]
				if !ok || got.Text != part.Text || got.Box != part.Box || !slices.Equal(got.SourceRanges, wantRefs) {
					t.Errorf("role did not retain source text/whole box: %+v", got)
				}
				if !slices.Equal(result.Blocks[0].SourceRanges, block.SourceRanges) || result.Blocks[0].Text != block.Text {
					t.Fatal("original evidence mutated")
				}
			})
		}
	}
	for _, role := range recognitionRoles {
		if slices.Contains(roles, role) {
			continue
		}
		switch role {
		case "fixed_label", "illustration", "body_separator", "body_date", "body_transcriber", "body_editor":
			if rangedNativeText(RecognitionBlock{Role: role, Mode: "native", SourceRanges: []RecognitionSourceRange{{ID: part.ID, End: 2}, {ID: part.ID, Start: 3, End: 5}}}) {
				t.Errorf("omitted or dedicated fixed role entered generic coalescing: %s", role)
			}
		default:
			t.Errorf("unverified recognition role: %s", role)
		}
	}
}

func TestRetainedNativeRoleAssembly(t *testing.T) {
	for _, role := range []string{"cover_welcome", "hymn_verse", "announcement"} {
		t.Run(role, func(t *testing.T) {
			source, _, whole := recognitionDocumentFixture(t)
			var pi, bi int
			found := false
			for i, result := range whole {
				for j, block := range result.Blocks {
					if block.Role == role {
						pi, bi, found = i, j, true
						break
					}
				}
				if found {
					break
				}
			}
			if !found {
				t.Fatal("retained role fixture absent")
			}
			block := &whole[pi].Blocks[bi]
			text := "IN ME"
			if role == "cover_welcome" {
				text = "Welcome： " + text
			}
			var part *GeometryText
			for i := range source.Pages[pi].Texts {
				p := &source.Pages[pi].Texts[i]
				if p.Text == block.Text && p.Box == block.Box {
					part = p
					break
				}
			}
			if part == nil {
				t.Fatal("retained native text missing")
			}
			part.Text, part.Box.Width = text, .02*float64(len([]rune(text)))
			for i, point := range []rune(text) {
				if !unicode.IsSpace(point) {
					source.Pages[pi].Glyphs = append(source.Pages[pi].Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: part.Box.X + .02*float64(i), Y: part.Box.Y, Width: .02, Height: part.Box.Height}})
				}
			}
			pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 4))
			if err != nil {
				t.Fatal(err)
			}
			block.Text, block.Box, _ = recognitionNativeValue(pages[pi], *block)
			split := slices.Clone(whole)
			split[pi].Blocks = slices.Clone(whole[pi].Blocks)
			b := &split[pi].Blocks[bi]
			id := b.SourceIDs[0]
			end := len([]rune(text))
			b.SourceIDs = []string{}
			b.SourceRanges = []RecognitionSourceRange{{ID: id, End: end - 3}, {ID: id, Start: end - 2, End: end}}
			b.Text, b.Box, _ = recognitionNativeValue(pages[pi], *b)
			var reference []byte
			var referenceIssues []ReviewIssue
			for _, result := range [][]RecognitionResult{whole, split} {
				candidate, issues, err := assembleRecognition(source, pages, result, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets, "v13")
				if err != nil {
					t.Fatal(err)
				}
				printed := false
				for i := range candidate.Document.Components {
					for _, block := range componentBlocks(&candidate.Document.Components[i]) {
						printed = printed || privateBlockText(*block) == "IN ME"
					}
				}
				if !printed {
					t.Fatal("retained source text changed")
				}
				raw, _ := json.Marshal(candidate.Document)
				if reference == nil {
					reference, referenceIssues = raw, slices.Clone(issues)
				} else if string(raw) != string(reference) || !slices.Equal(issues, referenceIssues) {
					t.Fatal("retained role layout or review differed")
				}
			}
		})
	}
}

func TestSpeakerTextPartitionsPreserveReview(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		t.Run(separator, func(t *testing.T) {
			source, pages, whole := speakerGeometryFixture(t, separator, "same-printed-merged-whole", .14, .324, 0)
			_, _, split := speakerGeometryFixture(t, separator, "same-printed-merged-ranges", .14, .324, 0)
			var reference []byte
			for _, reverse := range []bool{false, true} {
				first, second := whole, split
				if reverse {
					first, second = second, first
				}
				verifyAttributionReads(t, source, pages, first, second, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
					body := candidate.Document.Components[2].BodySection
					if len(body.Contributors) != 1 || privateBlockText(body.Contributors[0].Name) != "林小明 王子文" || !slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
						return issue.BlockID == body.Title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
					}) {
						t.Fatal("speaker partition normalized away ambiguity or printed whitespace")
					}
					raw, _ := json.Marshal(candidate.Document)
					if reference == nil {
						reference = raw
					} else if string(raw) != string(reference) {
						t.Fatal("equivalent speaker partitions rendered differently")
					}
				})
			}
		})
	}
}

func TestProsePartitionsPreserveOwnership(t *testing.T) {
	for _, kind := range []string{"other-role-space", "other-role-visible", "missing-visible", "separate-blocks", "missing-glyphs"} {
		t.Run(kind, func(t *testing.T) {
			source, pages, whole, split, _, _ := proseSegmentationFixture(t, "～", " ", false, false, false)
			block := &split[2].Blocks[3]
			id := block.SourceRanges[0].ID
			if kind == "missing-glyphs" {
				source.Pages[2].Glyphs = slices.DeleteFunc(source.Pages[2].Glyphs, func(glyph GeometryGlyph) bool { return glyph.Box.Y == .2 })
				var err error
				pages, err = PrepareRecognitionPages(source, recognitionRasters(t, 5))
				if err != nil || !validMaterializedRecognition(pages[2], whole[2]) {
					t.Fatal("whole prose must retain its original box", err)
				}
			}
			if kind == "other-role-visible" || kind == "missing-visible" {
				block.SourceRanges[0].End = 1
				block.Text, block.Box, _ = recognitionNativeValue(pages[2], *block)
			}
			if kind == "missing-visible" || kind == "missing-glyphs" {
				if validMaterializedRecognition(pages[2], split[2]) {
					t.Fatal("invalid partial prose proof accepted")
				}
				if _, _, err := assembleRecognition(source, pages, split, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13"); err == nil {
					t.Fatal("invalid raw prose bypassed pre-coalescing validation")
				}
				return
			}
			if kind == "separate-blocks" {
				first, second := *block, *block
				first.SourceRanges = []RecognitionSourceRange{block.SourceRanges[0]}
				second.SourceRanges = []RecognitionSourceRange{block.SourceRanges[1]}
				first.Text, first.Box, _ = recognitionNativeValue(pages[2], first)
				second.Text, second.Box, _ = recognitionNativeValue(pages[2], second)
				split[2].Blocks = append(split[2].Blocks[:3], first, second)
			} else {
				other := RecognitionBlock{Role: "fixed_label", Group: "fixed", Mode: "visual", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: id, Start: 2, End: 3}}}
				if kind == "other-role-visible" {
					other.Mode = "native"
					other.SourceRanges[0].Start, other.SourceRanges[0].End = 1, 2
					other.Text, other.Box, _ = recognitionNativeValue(pages[2], other)
				}
				split[2].Blocks = append(split[2].Blocks, other)
				a, aOK := recognitionSemanticSHA256(pages[2], whole[2])
				b, bOK := recognitionSemanticSHA256(pages[2], split[2])
				if !aOK || !bOK || a == b {
					t.Fatal("another block's claim treated as the entire prose's ownership")
				}
			}
			if !validMaterializedRecognition(pages[2], split[2]) {
				t.Fatal("bounded separate source ownership fixture must validate")
			}
			canonical, ok := coalesceNativeTextRanges(pages[2], split[2])
			if !ok || len(canonical.Blocks) != len(split[2].Blocks) {
				t.Fatal("source block boundaries changed")
			}
			for i, original := range split[2].Blocks {
				if !slices.Equal(canonical.Blocks[i].SourceRanges, original.SourceRanges) || canonical.Blocks[i].Text != original.Text {
					t.Fatal("canonicalization crossed another block or role")
				}
			}
			candidate, _, err := assembleRecognition(source, pages, split, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
			if err != nil {
				t.Fatal(err)
			}
			body := candidate.Document.Components[2].BodySection
			if kind == "separate-blocks" {
				if len(body.Blocks) != 2 || privateBlockText(body.Blocks[0]) != "IN" || privateBlockText(body.Blocks[1]) != "ME" {
					t.Fatal("separate prose blocks merged", body.Blocks)
				}
			} else if len(body.Blocks) != 1 || privateBlockText(body.Blocks[0]) != split[2].Blocks[3].Text {
				t.Fatal("prose claimed another role's source")
			}
		})
	}
}
