package onlinebulletins

import (
	"fmt"
	"slices"
	"testing"
)

func independentColumnFixture(t *testing.T, sep, mode, scenario string) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	source, _, full, _ := visualTitleSpeakerFixture(t, sep, mode != "native", mode == "visual-partial")
	page := &source.Pages[2]
	separatorX, speakerX, row := .22, .65, .08
	if scenario != "speaker-only" {
		separatorX = .63
	}
	if scenario == "other-row" {
		row = .13
	}
	page.Frames = append(page.Frames, GeometryFrame{Element: "bodyHeadingFrame", Box: Box{X: .55, Y: row, Width: .08, Height: .02}})
	for i := range page.Texts {
		part := &page.Texts[i]
		switch part.Text {
		case sep:
			part.Box.X, part.Box.Y = separatorX, row
		case "甲乙":
			part.Box.X, part.Box.Y = speakerX, row
		}
	}
	for i := range page.Glyphs {
		glyph := &page.Glyphs[i]
		switch glyph.Text {
		case sep:
			glyph.Box.X, glyph.Box.Y = separatorX, row
		case "甲":
			glyph.Box.X, glyph.Box.Y = speakerX, row
		case "乙":
			glyph.Box.X, glyph.Box.Y = speakerX+.02, row
		}
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	for i := range full[2].Blocks {
		b := &full[2].Blocks[i]
		if b.Mode == "visual" {
			continue
		}
		for _, part := range pages[2].Native {
			if part.Text == b.Text {
				b.SourceIDs, b.Box = []string{part.ID}, part.Box
			}
		}
	}
	return source, pages, full
}

func TestIndependentColumns(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, mode := range []string{"native", "visual-partial", "visual"} {
			for _, scenario := range []string{"speaker-only", "whole-group", "other-row"} {
				if scenario == "other-row" && mode != "visual" {
					continue
				}
				t.Run(fmt.Sprintf("%s/%s/%s", sep, mode, scenario), func(t *testing.T) {
					source, pages, borrowed := independentColumnFixture(t, sep, mode, scenario)
					if !validMaterializedRecognition(pages[2], borrowed[2]) {
						t.Fatal("invalid fixture", borrowed[2])
					}
					candidate, issues, err := assembleRecognition(source, pages, borrowed, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
					if err != nil {
						t.Fatal(err)
					}
					checkOmittedAttribution(t, candidate, issues, "甲乙", true, false)
					verifyAttributionReads(t, source, pages, borrowed, borrowed, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkOmittedAttribution(t, candidate, issues, "甲乙", true, true)
					})
					omitted := slices.Clone(borrowed)
					omitted[2].Blocks = slices.Clone(borrowed[2].Blocks)
					for _, i := range []int{1, 2} {
						omitted[2].Blocks[i].Role, omitted[2].Blocks[i].Group = "fixed_label", "fixed"
					}
					verifyPersistentDisagreement(t, pages[2], omitted[2], borrowed[2])
					verifyAttributionReadSequence(t, source, pages, omitted, borrowed, []int{2, 2, 4, 2, 2}, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkOmittedAttribution(t, candidate, issues, "甲乙", true, true)
					})
					verifyAttributionReadSequence(t, source, pages, borrowed, omitted, []int{2, 2, 4, 2, 2}, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkOmittedAttribution(t, candidate, issues, "", scenario == "speaker-only", true)
					})
				})
			}
		}
	}
}

func TestInterveningTopic(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, mode := range []string{"native", "visual-partial", "visual"} {
			t.Run(sep+"/"+mode, func(t *testing.T) {
				source, pages, borrowed := independentColumnFixture(t, sep, mode, "whole-group")
				borrowed[2].Blocks = slices.Insert(borrowed[2].Blocks, 3, RecognitionBlock{Role: "body_topic", Group: "new-article", Mode: "visual", Text: "另一欄主題", Box: Box{X: .55, Y: .08, Width: .079, Height: .02}, SourceIDs: []string{}})
				verifyAttributionReads(t, source, pages, borrowed, borrowed, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
					checkOmittedAttribution(t, candidate, issues, "甲乙", true, true)
				})
			})
		}
	}
}

func TestUncertainVisualOmittedAttribution(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, scenario := range []string{"no-frame", "common-misplacement", "distant-misplacement"} {
			t.Run(sep+"/"+scenario, func(t *testing.T) {
				source, pages, _, omitted := omittedAttributionFixture(t, sep, "visual", "split-omitted")
				if scenario == "no-frame" {
					source.Pages[2].Frames = nil
					var err error
					pages, err = PrepareRecognitionPages(source, recognitionRasters(t, 5))
					if err != nil {
						t.Fatal(err)
					}
				} else if scenario == "common-misplacement" {
					omitted[2].Blocks[0].Box.Y = .103
				} else {
					omitted[2].Blocks[0].Box.X, omitted[2].Blocks[0].Box.Y = .55, .13
				}
				candidate, issues, err := assembleRecognition(source, pages, omitted, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
				if err != nil {
					t.Fatal(err)
				}
				checkOmittedAttribution(t, candidate, issues, "", true, false)
				verifyAttributionReads(t, source, pages, omitted, omitted, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
					checkOmittedAttribution(t, candidate, issues, "", true, true)
				})
			})
		}
	}
}

func TestAdjacentDifferentHeadingFrame(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, mode := range []string{"native", "visual-partial", "visual"} {
			t.Run(sep+"/"+mode, func(t *testing.T) {
				source, _, full, _ := visualTitleSpeakerFixture(t, sep, mode != "native", mode == "visual-partial")
				source.Pages[2].Frames = append(source.Pages[2].Frames, GeometryFrame{Element: "bodyHeadingFrame", Box: Box{X: .24, Y: .08, Width: .08, Height: .02}})
				pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
				if err != nil {
					t.Fatal(err)
				}
				verifyAttributionReads(t, source, pages, full, full, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
					checkOmittedAttribution(t, candidate, issues, "甲乙", true, true)
				})
			})
		}
	}
}

func TestIndependentColumnArticles(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, scenario := range []string{"complete-columns", "native-no-attribution", "unframed-no-attribution", "unframed-neighbor", "borrowed-right"} {
			for _, rightMode := range []string{"native", "visual"} {
				if scenario == "borrowed-right" && rightMode == "native" {
					continue // The native title itself already prevents skipped-source adjacency.
				}
				t.Run(fmt.Sprintf("%s/%s/%s", sep, scenario, rightMode), func(t *testing.T) {
					var source GeometryDocument
					var full []RecognitionResult
					if scenario == "unframed-no-attribution" || scenario == "unframed-neighbor" {
						source, _, _, full = omittedAttributionFixture(t, sep, "visual", "no-attribution")
						source.Pages[2].Frames = nil
					} else if scenario == "native-no-attribution" {
						source, _, _, full = omittedAttributionFixture(t, sep, "native", "no-attribution")
					} else if scenario == "borrowed-right" {
						source, _, full = independentColumnFixture(t, sep, "visual", "whole-group")
					} else {
						source, _, full, _ = visualTitleSpeakerFixture(t, sep, true, false)
					}
					page := &source.Pages[2]
					origin, row := .55, .08
					if scenario == "unframed-neighbor" {
						origin, row = .14, .105
					}
					if scenario != "borrowed-right" {
						page.Frames = append(page.Frames, GeometryFrame{Element: "bodyHeadingFrame", Box: Box{X: origin, Y: row, Width: .08, Height: .02}})
					}
					var right []RecognitionBlock
					add := func(role, value string, box Box, mode string) {
						block := RecognitionBlock{Role: role, Group: "second-article", Mode: mode, Text: value, Box: box, SourceIDs: []string{}}
						if role == "body_title" {
							block.SectionKind = "reflection"
						}
						right = append(right, block)
						if mode == "native" {
							page.Texts = append(page.Texts, GeometryText{Text: value, FontFamily: "MingLiU", FontSize: 12, Box: box})
							if box.Y == row {
								for i, point := range []rune(value) {
									page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: box.X + .02*float64(i), Y: box.Y, Width: .02, Height: .02}})
								}
							}
						}
					}
					width := .08
					if rightMode == "visual" {
						width = .079
					}
					add("body_title", "另一篇章", Box{X: origin, Y: row, Width: width, Height: .02}, rightMode)
					if scenario != "borrowed-right" {
						// Keep the two separators distinct by their source positions, despite identical text.
						add("body_separator", sep, Box{X: origin + .08, Y: row, Width: .02, Height: .02}, "native")
						add("body_speaker", "丙丁", Box{X: origin + .10, Y: row, Width: .04, Height: .02}, "native")
					}
					add("body_paragraph", "第二篇內文。", Box{X: origin, Y: .25, Width: .20, Height: .02}, "native")
					full[2].Blocks = append(full[2].Blocks, right...)
					pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
					if err != nil {
						t.Fatal(err)
					}
					for i := range full[2].Blocks {
						b := &full[2].Blocks[i]
						if b.Mode != "native" {
							continue
						}
						for _, part := range pages[2].Native {
							if part.Text == b.Text && part.Box == b.Box {
								b.SourceIDs = []string{part.ID}
							}
						}
					}
					if !validMaterializedRecognition(pages[2], full[2]) {
						t.Fatal("invalid distinct article fixture", full[2])
					}
					nearby := slices.Clone(full)
					nearby[2].Blocks = slices.Clone(full[2].Blocks)
					if nearby[2].Blocks[0].Mode == "visual" {
						nearby[2].Blocks[0].Box.X += .0005
					}
					for _, reverse := range []bool{false, true} {
						a, b := full, nearby
						if reverse {
							a, b = b, a
						}
						verifyAttributionReads(t, source, pages, a, b, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
							wantLeft := "甲乙"
							if scenario == "unframed-no-attribution" || scenario == "unframed-neighbor" || scenario == "native-no-attribution" {
								wantLeft = ""
							}
							borrowed := scenario == "borrowed-right"
							checkOmittedAttribution(t, candidate, issues, wantLeft, borrowed, true)
							second := candidate.Document.Components[3].BodySection
							if privateBlockText(second.Title) != "另一篇章" || (slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
								return issue.Code == "ambiguous_body_heading" && issue.BlockID == second.Title.ID && issue.Blocking
							})) != borrowed {
								t.Fatalf("second article review changed: %v", issues)
							}
							if !borrowed && (len(second.Contributors) != 1 || privateBlockText(second.Contributors[0].Name) != "丙丁") {
								t.Fatal("independent speaker changed", second.Contributors)
							}
						})
					}
				})
			}
		}
	}
}

func TestPrintedSpaceCannotBridgeDistance(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		t.Run(sep, func(t *testing.T) {
			verifySpeakerGeometry(t, sep, "same-printed-separate", .14, .65, 0, true)
		})
	}
}
