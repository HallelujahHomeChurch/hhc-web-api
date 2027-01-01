package onlinebulletins

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func retainedSpeakerSourceFixture(t *testing.T, sep, mode, kind string, topic bool) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	src, _, res := recognitionDocumentFixture(t)
	pg := GeometryPage{Number: 3, Width: src.Pages[1].Width, Height: src.Pages[1].Height}
	answer := RecognitionResult{Page: 3, Blocks: []RecognitionBlock{}, UnassignedIDs: []string{}}
	frame := func(x, y float64) {
		pg.Frames = append(pg.Frames, GeometryFrame{Element: "bodyHeadingFrame", Box: Box{X: x, Y: y, Width: .08, Height: .02}})
	}
	text := func(v string, x, y float64) Box {
		box := Box{X: x, Y: y, Width: .02 * float64(len([]rune(v))), Height: .02}
		pg.Texts = append(pg.Texts, GeometryText{Text: v, FontFamily: "MingLiU", FontSize: 12, Box: box})
		for i, r := range []rune(v) {
			pg.Glyphs = append(pg.Glyphs, GeometryGlyph{Text: string(r), Box: Box{X: x + float64(i)*.02, Y: y, Width: .02, Height: .02}})
		}
		return box
	}
	add := func(role, g, v string, x, y float64, style string) {
		b := RecognitionBlock{Role: role, Group: g, Text: v, SourceIDs: []string{}, Mode: "native"}
		if role == "body_title" {
			b.SectionKind = "reflection"
		}
		if style == "native" {
			b.Box = text(v, x, y)
		} else {
			b.Mode = "visual"
			b.Box = Box{X: x, Y: y, Width: .079, Height: .02}
			if style == "mixed" {
				text("光", x+.059, y)
			}
		}
		answer.Blocks = append(answer.Blocks, b)
	}
	if !strings.HasPrefix(kind, "no-frame") && kind != "direct-no-frame" {
		frame(.12, .08)
	}
	add("body_title", "a", "信心之光", .12, .08, mode)
	if strings.Contains(kind, "shift") {
		answer.Blocks[0].Box.X = .36
		answer.Blocks[0].Box.Y = .15
	}
	x, y, sx := .20, .08, .22
	if kind == "row" {
		y = .14
	}
	if kind == "whole" || kind == "row" || strings.HasPrefix(kind, "hidden") && kind != "hidden-local" || kind == "neither" || kind == "two" {
		x = .66
	}
	if kind == "speaker" || x > .6 || kind == "direct-far" {
		sx = .68
		frame(.58, y)
	}
	if kind == "direct" || kind == "direct-no-frame" {
		sx = .20
	}
	if kind == "two" {
		add("body_paragraph", "a", "左側內文。", .12, .23, "native")
		add("body_title", "b", "平安之歌", .58, y, "visual")
	}
	g := "a"
	if kind == "two" {
		g = "b"
	}
	if !strings.HasPrefix(kind, "direct") {
		add("body_separator", g, sep, x, y, "native")
	}
	add("body_speaker", g, "林田", sx, y, "native")
	if topic {
		style := "visual"
		if kind == "hidden-native" {
			style = "native"
		}
		add("body_topic", "a", "右側主題", .58, y, style)
	}
	if kind == "two" {
		add("body_paragraph", "b", "右側內文。", .58, .27, "native")
	} else {
		add("body_paragraph", "a", "左側內文。", .12, .23, "native")
	}
	for i := range answer.Blocks {
		b := &answer.Blocks[i]
		if (strings.HasPrefix(kind, "hidden") && b.Role == "body_separator") || ((kind == "neither" || kind == "no-frame" || strings.Contains(kind, "shift")) && (b.Role == "body_separator" || b.Role == "body_speaker")) {
			b.Role = "fixed_label"
			b.Group = "fixed"
		}
	}
	src.Pages = slices.Insert(src.Pages, 2, pg)
	res = slices.Insert(res, 2, answer)
	for i := range res {
		src.Pages[i].Number = i + 1
		res[i].Page = i + 1
	}
	pages, err := PrepareRecognitionPages(src, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	for i := range res {
		for j := range res[i].Blocks {
			b := &res[i].Blocks[j]
			if b.Mode == "native" {
				b.SourceIDs = []string{}
			}
			for _, n := range pages[i].Native {
				if (b.Mode == "native" && b.Text == n.Text && b.Box == n.Box) || (b.Mode == "visual" && n.Text == "光" && b.Group == "a" && b.Role == "body_title") {
					b.SourceIDs = append(b.SourceIDs, n.ID)
				}
			}
		}
	}
	for i, p := range pages {
		if !validMaterializedRecognition(p, res[i]) {
			t.Fatalf("bad p%d %+v", i+1, res[i])
		}
	}
	return src, pages, res
}
func checkRetainedSpeakerSourceFixture(t *testing.T, s GeometryDocument, p []RecognitionPage, r []RecognitionResult, review bool, kind string) {
	t.Helper()
	check := func(replay int, c DocumentCandidate, issues []ReviewIssue) {
		body := c.Document.Components[2].BodySection
		if privateBlockText(body.Title) != "信心之光" || body.Title.Sentences[0].Source.Page != 3 {
			t.Fatal("title or page changed")
		}
		names := ""
		for _, a := range body.Contributors {
			names += privateBlockText(a.Name)
		}
		wantName := "林田"
		if kind == "two" || kind == "neither" || kind == "no-frame" || strings.Contains(kind, "shift") {
			wantName = ""
		}
		if names != wantName {
			t.Fatalf("speaker changed: got %q want %q", names, wantName)
		}
		if kind == "two" {
			b := c.Document.Components[3].BodySection
			if names != "" || privateBlockText(b.Title) != "平安之歌" || len(b.Contributors) != 1 || privateBlockText(b.Contributors[0].Name) != "林田" {
				t.Fatal("article ownership")
			}
		}
		heading := slices.ContainsFunc(issues, func(i ReviewIssue) bool {
			return i.Code == "ambiguous_body_heading" && i.BlockID == body.Title.ID && i.SourcePage == 3 && i.Blocking
		})
		empty := ValidateReview(issues, nil)
		if replay == 0 {
			t.Logf("title=信心之光 speaker=%q headingReview=%t nilAccept=%v issues=%v", names, heading, empty, issues)
		}
		if heading != review || (empty != nil) != review {
			t.Errorf("review expected=%t actual=%t nilAccept=%v issues=%v", review, heading, empty, issues)
		}
	}
	verifyAttributionReads(t, s, p, r, r, check)
	if strings.HasPrefix(kind, "hidden") {
		alt := slices.Clone(r)
		alt[2].Blocks = slices.Clone(r[2].Blocks)
		for j := range alt[2].Blocks {
			b := &alt[2].Blocks[j]
			if b.Role == "body_speaker" || b.Role == "body_separator" {
				b.Role = "fixed_label"
				b.Group = "fixed"
			}
		}
		verifyAttributionReadSequence(t, s, p, alt, r, []int{2, 2, 4, 2, 2}, check)
		explicit := slices.Clone(r)
		explicit[2].Blocks = slices.Clone(r[2].Blocks)
		for j := range explicit[2].Blocks {
			b := &explicit[2].Blocks[j]
			if b.Role == "fixed_label" && isSpeakerSeparator(b.Text) {
				b.Role, b.Group = "body_separator", "a"
			}
		}
		verifyPersistentDisagreement(t, p[2], r[2], explicit[2])
		verifyAttributionReadSequence(t, s, p, explicit, r, []int{2, 2, 4, 2, 2}, check)
		review = kind != "hidden-local"
		verifyAttributionReadSequence(t, s, p, r, explicit, []int{2, 2, 4, 2, 2}, check)
	}
}

func TestRetainedSpeakerSourceOwnership(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, mode := range []string{"native", "mixed", "visual"} {
			for _, scenario := range []string{"hidden", "hidden-topic", "hidden-native", "hidden-local", "direct", "direct-far", "normal", "two"} {
				t.Run(fmt.Sprintf("%s/%s/%s", sep, mode, scenario), func(t *testing.T) {
					kind := strings.TrimSuffix(scenario, "-topic")
					s, p, r := retainedSpeakerSourceFixture(t, sep, mode, kind, scenario == "hidden-topic" || scenario == "hidden-native")
					checkRetainedSpeakerSourceFixture(t, s, p, r, strings.HasPrefix(kind, "hidden") || kind == "direct-far", kind)
				})
			}
		}
		t.Run(sep+"/visual/direct-no-frame", func(t *testing.T) {
			s, p, r := retainedSpeakerSourceFixture(t, sep, "visual", "direct-no-frame", false)
			checkRetainedSpeakerSourceFixture(t, s, p, r, false, "direct-no-frame")
		})
		t.Run(sep+"/visual/no-frame-shift", func(t *testing.T) {
			s, p, r := retainedSpeakerSourceFixture(t, sep, "visual", "no-frame-shift", false)
			checkRetainedSpeakerSourceFixture(t, s, p, r, true, "no-frame-shift")
			first := slices.Clone(r)
			first[2].Blocks = slices.Clone(r[2].Blocks)
			first[2].Blocks[0].Text = "信心之先"
			verifyAttributionReadSequence(t, s, p, first, r, []int{2, 2, 4, 2, 2}, func(_ int, c DocumentCandidate, issues []ReviewIssue) {
				body := c.Document.Components[2].BodySection
				if privateBlockText(body.Title) != "信心之光" || len(body.Contributors) != 0 || ValidateReview(issues, nil) == nil {
					t.Errorf("unresolved native attribution accepted or guessed: %v", issues)
				}
			})
		})
		t.Run(sep+"/visual/no-frame-unrelated", func(t *testing.T) {
			s, p, r := retainedSpeakerSourceFixture(t, "欄", "visual", "no-frame-shift", false)
			checkRetainedSpeakerSourceFixture(t, s, p, r, false, "no-frame-shift")
		})
	}
}

func TestContinuousTitleSpeakerBoundary(t *testing.T) {
	source, pages, unsigned, _ := omittedAttributionFixture(t, "～", "native", "no-attribution")
	cut := slices.Clone(unsigned)
	cut[2].Blocks = slices.Clone(unsigned[2].Blocks)
	title := cut[2].Blocks[0]
	parts := []RecognitionBlock{title, title}
	parts[1].Role, parts[1].SectionKind = "body_speaker", ""
	for i := range parts {
		b := &parts[i]
		b.SourceIDs = []string{}
		b.SourceRanges = []RecognitionSourceRange{{ID: title.SourceIDs[0], Start: i * 2, End: i*2 + 2}}
		var ok bool
		b.Text, b.Box, ok = recognitionNativeValue(pages[2], *b)
		if !ok {
			t.Fatal("invalid source cut")
		}
	}
	cut[2].Blocks = slices.Replace(cut[2].Blocks, 0, 1, parts...)
	check := func(c DocumentCandidate, issues []ReviewIssue, split bool) {
		body := c.Document.Components[2].BodySection
		if split {
			if privateBlockText(body.Title) != "好的" || len(body.Contributors) != 1 || privateBlockText(body.Contributors[0].Name) != "明天" || ValidateReview(issues, nil) == nil {
				t.Errorf("continuous source split accepted or changed: %v", issues)
			}
		} else {
			checkOmittedAttribution(t, c, issues, "", false, true)
		}
	}
	for _, tc := range []struct {
		name        string
		first, last []RecognitionResult
		calls       []int
		split       bool
	}{
		{"cut", cut, cut, []int{2, 2, 2, 2, 2}, true},
		{"unsigned", unsigned, unsigned, []int{2, 2, 2, 2, 2}, false},
		{"four-cut", unsigned, cut, []int{2, 2, 4, 2, 2}, true},
		{"four-unsigned", cut, unsigned, []int{2, 2, 4, 2, 2}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verifyAttributionReadSequence(t, source, pages, tc.first, tc.last, tc.calls, func(_ int, c DocumentCandidate, issues []ReviewIssue) { check(c, issues, tc.split) })
		})
	}
}

func TestUnresolvedAttributionRangeOwnership(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, representation := range []string{"split", "one", "visual", "joined", "unrelated-frame", "distant"} {
			t.Run(sep+"/"+representation, func(t *testing.T) {
				s, p, whole := retainedSpeakerSourceFixture(t, sep, "visual", "no-frame-shift", false)
				proposal := slices.Clone(whole)
				proposal[2].Blocks = slices.Clone(whole[2].Blocks)
				blocks := proposal[2].Blocks
				switch representation {
				case "split", "one":
					name := blocks[2]
					name.SourceRanges = []RecognitionSourceRange{{ID: name.SourceIDs[0], End: 1}, {ID: name.SourceIDs[0], Start: 1, End: 2}}
					name.SourceIDs = []string{}
					if representation == "one" {
						blocks[2] = name
					} else {
						a, b := name, name
						a.SourceRanges, b.SourceRanges = name.SourceRanges[:1], name.SourceRanges[1:]
						for _, block := range []*RecognitionBlock{&a, &b} {
							block.Text, block.Box, _ = recognitionNativeValue(p[2], *block)
						}
						blocks = slices.Replace(blocks, 2, 3, a, b)
					}
				case "visual":
					for i := 1; i < 3; i++ {
						blocks[i].Mode, blocks[i].Text = "visual", ""
					}
				case "joined", "unrelated-frame", "distant":
					page := &s.Pages[2]
					if representation == "joined" {
						page.Texts[0].Text += page.Texts[1].Text
						page.Texts[0].Box.Width += page.Texts[1].Box.Width
						page.Texts = slices.Delete(page.Texts, 1, 2)
					} else if representation == "unrelated-frame" {
						page.Frames = []GeometryFrame{{Element: "bodyHeadingFrame", Box: Box{X: .61, Y: .61, Width: .12, Height: .02}}}
					} else {
						page.Texts[1].Box.X = .60
						for i := range page.Glyphs {
							if page.Glyphs[i].Box.Y == .08 && page.Glyphs[i].Box.X >= .22 {
								page.Glyphs[i].Box.X += .38
							}
						}
					}
					var err error
					p, err = PrepareRecognitionPages(s, recognitionRasters(t, 5))
					if err != nil {
						t.Fatal(err)
					}
					if representation == "joined" {
						blocks[1].Text, blocks[1].Box = p[2].Native[0].Text, p[2].Native[0].Box
						blocks = slices.Delete(blocks, 2, 3)
						blocks[2].SourceIDs = []string{p[2].Native[1].ID}
					} else if representation == "distant" {
						blocks[2].Box = p[2].Native[1].Box
					}
				}
				proposal[2].Blocks = blocks
				check := func(_ int, c DocumentCandidate, issues []ReviewIssue) {
					body := c.Document.Components[2].BodySection
					if privateBlockText(body.Title) != "信心之光" || len(body.Contributors) != 0 || (ValidateReview(issues, nil) != nil) != (representation != "distant") {
						t.Errorf("unresolved attribution classification changed: %v", issues)
					}
				}
				verifyAttributionReads(t, s, p, proposal, proposal, check)
				if representation == "split" || representation == "one" {
					verifyAttributionReads(t, s, p, whole, proposal, check)
					verifyAttributionReads(t, s, p, proposal, whole, check)
					wrong := slices.Clone(proposal)
					wrong[2].Blocks = slices.Clone(proposal[2].Blocks)
					wrong[2].Blocks[0].Text = "信心之先"
					verifyAttributionReadSequence(t, s, p, wrong, proposal, []int{2, 2, 4, 2, 2}, check)
				}
			})
		}
	}
}
