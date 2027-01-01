package onlinebulletins

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func visualCrossTitleFixture(t *testing.T, separator string, partial, priorFrame, nextFrame bool, prose string, box Box) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	source, _, results := splitTitleFixture(t, "fixed_label", priorFrame, nextFrame, separator, true, .14, prose)
	page := &source.Pages[2]
	page.Texts = slices.Clone(page.Texts[1:])
	page.Glyphs = slices.Clone(page.Glyphs[4:])
	if partial {
		last := Box{X: .200, Y: .08, Width: .018, Height: .02}
		page.Texts = append(page.Texts, GeometryText{Text: "天", FontFamily: "MingLiU", FontSize: 12, Box: last})
		page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: "天", Box: last})
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	title := &results[2].Blocks[0]
	title.Mode, title.Box, title.SourceIDs = "visual", box, []string{}
	for _, part := range pages[2].Native {
		if part.Text == "天" {
			title.SourceIDs = append(title.SourceIDs, part.ID)
			continue
		}
		for i := 1; i < len(results[2].Blocks); i++ {
			block := &results[2].Blocks[i]
			if block.Text == part.Text {
				block.SourceIDs = []string{part.ID}
				block.Box = part.Box
				break
			}
		}
	}
	return source, pages, results
}

func checkVisualCrossTitle(t *testing.T, candidate DocumentCandidate, issues []ReviewIssue, verified bool, wantReview bool) {
	t.Helper()
	if candidate.Document == nil {
		t.Fatal("missing candidate")
	}
	title := candidate.Document.Components[2].BodySection.Title
	if privateBlockText(title) != "好的明天" || title.Sentences[0].Source.Page != 3 {
		t.Fatal("visual title was guessed or moved", title)
	}
	var reviewPages []int
	for _, issue := range issues {
		if issue.Code == "ambiguous_body_heading" && issue.BlockID == title.ID && issue.Blocking {
			reviewPages = append(reviewPages, issue.SourcePage)
		}
	}
	var expected []int
	if wantReview {
		expected = []int{2}
	}
	if !slices.Equal(reviewPages, expected) {
		t.Errorf("cross-page review pages=%v want=%v", reviewPages, expected)
	}
	if verified && (ValidateReview(issues, nil) != nil) != wantReview {
		t.Errorf("empty acceptance changed: want review=%t, issues=%v", wantReview, issues)
	}
}

func TestCrossTitle(t *testing.T) {
	base := Box{X: .14, Y: .08, Width: .079, Height: .02}
	nearX, farX := Box{X: .161, Y: .08, Width: .055, Height: .02}, Box{X: .163, Y: .08, Width: .055, Height: .02}
	nearY, farY := Box{X: .14, Y: .101, Width: .079, Height: .02}, Box{X: .14, Y: .103, Width: .079, Height: .02}
	shift := Box{X: .164, Y: .08, Width: .055, Height: .02}
	micro := Box{X: .1405, Y: .08, Width: .079, Height: .02}
	for _, sep := range []string{"~", "～", "〜"} {
		for _, tc := range []struct {
			name                                       string
			a, b                                       Box
			partial, priorFrame, noNextFrame, repeated bool
		}{
			{name: "x-boundary", a: nearX, b: farX},
			{name: "y-boundary", a: nearY, b: farY},
			{name: "x-shift", a: base, b: shift},
			{name: "y-shift", a: base, b: farY},
			{name: "partial-boundary", a: nearX, b: farX, partial: true},
			{name: "partial-shift", a: base, b: shift, partial: true},
			{name: "prior-frame", a: base, b: shift, priorFrame: true},
			{name: "prose-repeat", a: base, b: farY, repeated: true},
			{name: "small-shift", a: base, b: micro},
			{name: "no-frame", a: base, b: farY, noNextFrame: true},
		} {
			t.Run(fmt.Sprintf("%s/%s", sep, tc.name), func(t *testing.T) {
				prose := "今天有盼望。"
				if tc.repeated {
					prose = "看見美好的明天。"
				}
				source, pages, first := visualCrossTitleFixture(t, sep, tc.partial, tc.priorFrame, !tc.noNextFrame, prose, tc.a)
				second := slices.Clone(first)
				second[2].Blocks = slices.Clone(first[2].Blocks)
				second[2].Blocks[0].Box = tc.b
				if tc.noNextFrame {
					// Without a source frame the displaced visual title cannot establish the native separator's ownership.
					verifyPersistentDisagreement(t, pages[2], first[2], second[2])
					verifyAttributionReadSequence(t, source, pages, first, second, []int{2, 2, 4, 2, 2}, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkTitleReview(t, candidate, issues, "好的明天", "甲", 3, []int{3}, true)
					})
					verifyAttributionReadSequence(t, source, pages, second, first, []int{2, 2, 4, 2, 2}, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkVisualCrossTitle(t, candidate, issues, true, true)
					})
					return
				}
				for _, proposal := range [][]RecognitionResult{first, second} {
					if !validMaterializedRecognition(pages[2], proposal[2]) {
						t.Fatal("fixture invalid", proposal[2])
					}
					candidate, issues, err := assembleRecognition(source, pages, proposal, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
					if err != nil {
						t.Fatal(err)
					}
					checkVisualCrossTitle(t, candidate, issues, false, true)
				}
				for _, reverse := range []bool{false, true} {
					a, b := first, second
					if reverse {
						a, b = b, a
					}
					verifyAttributionReads(t, source, pages, a, b, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkVisualCrossTitle(t, candidate, issues, true, true)
					})
				}
			})
		}
	}
}

func TestCrossTitleRetainedSourceControl(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, role := range []string{"body_paragraph", "body_editor"} {
			t.Run(sep+"/"+role, func(t *testing.T) {
				source, pages, first := visualCrossTitleFixture(t, sep, false, false, true, "今天有盼望。", Box{X: .14, Y: .08, Width: .079, Height: .02})
				for i := range first[1].Blocks {
					block := &first[1].Blocks[i]
					if block.Text == "美" {
						block.Role, block.Group = role, "article"
					}
				}
				second := slices.Clone(first)
				second[2].Blocks = slices.Clone(first[2].Blocks)
				second[2].Blocks[0].Box.Y = .103
				for _, reverse := range []bool{false, true} {
					a, b := first, second
					if reverse {
						a, b = b, a
					}
					verifyAttributionReads(t, source, pages, a, b, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						checkVisualCrossTitle(t, candidate, issues, true, false)
					})
				}
			})
		}
	}
}

func TestCrossTitleRepairAndCache(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, reverse := range []bool{false, true} {
			for _, resolved := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/reverse=%t/resolved=%t", sep, reverse, resolved), func(t *testing.T) {
					inside, outside := Box{X: .14, Y: .08, Width: .079, Height: .02}, Box{X: .164, Y: .08, Width: .055, Height: .02}
					if reverse {
						inside, outside = outside, inside
					}
					source, pages, correct := visualCrossTitleFixture(t, sep, false, false, true, "今天有盼望。", inside)
					first := correct[2]
					first.Blocks = slices.Clone(correct[2].Blocks)
					first.Blocks[0].Text = "早的明天"
					confirmed := correct[2]
					confirmed.Blocks = slices.Clone(correct[2].Blocks)
					confirmed.Blocks[0].Box = outside
					calls := make([]int, len(pages))
					server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						var request struct {
							Input []struct {
								Content []struct{ Text string } `json:"content"`
							} `json:"input"`
						}
						var input struct{ Page int }
						if json.NewDecoder(r.Body).Decode(&request) != nil || json.Unmarshal([]byte(strings.TrimPrefix(request.Input[0].Content[0].Text, "SOURCE DATA:\n")), &input) != nil || input.Page < 1 || input.Page > len(pages) {
							t.Error("invalid simulated page request")
							return
						}
						index := input.Page - 1
						calls[index]++
						proposal := correct[index]
						if input.Page == 3 {
							switch calls[index] {
							case 1:
								proposal = first
							case 4:
								proposal = first
								if resolved {
									proposal = confirmed
								}
							}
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
					defer server.Close()
					client, err := NewAzureExtractor(server.URL, RecognitionDeployment, "key", "", server.Client())
					if err != nil {
						t.Fatal(err)
					}
					snapshot := ConversionTemplateSettings()
					job := ExtractionJob{Canonical: candidateIssue(), SourceAssetChecksum: source.SourceSHA256, TemplateSnapshot: &snapshot, ExtractorVersion: RecognitionExtractorVersion(), LeaseUntil: time.Now().Add(RecognitionJobTimeout)}
					store := &visualBoundaryStore{recognitionMemoryStore{pages: map[int]RecognitionCheckpoint{}}}
					runner := RecognitionRunner{Client: client, Store: store, Assets: validDocument(5).LayoutManifest.Assets, RendererVersion: "v13"}
					for replay := range 2 {
						candidate, issues, err := runner.Run(t.Context(), job, source, pages, nil)
						checkpoint := store.pages[3]
						if !resolved {
							if err == nil || candidate.Document != nil || checkpoint.Phase == "verified" || checkpoint.ErrorCode != "recognition_failed" || !slices.Equal(calls, []int{2, 2, 4, 0, 0}) {
								t.Errorf("replay=%d persistent disagreement advanced or repurchased: calls=%v phase=%s err=%v", replay, calls, checkpoint.Phase, err)
							}
							continue
						}
						if err != nil || candidate.Document == nil || !ValidRecognitionEvidence(candidate.Recognition, *candidate.Document) || !slices.Equal(calls, []int{2, 2, 4, 2, 2}) {
							t.Fatalf("replay=%d confirmed repair rejected or repurchased: calls=%v err=%v", replay, calls, err)
						}
						checkVisualCrossTitle(t, candidate, issues, true, true)
					}
					if !resolved {
						return
					}
					original := store.pages[3]
					changed := original
					changed.Result.Blocks = slices.Clone(original.Result.Blocks)
					changed.Result.Blocks[0].Box = inside
					store.pages[3] = changed
					// A later checkpoint also binds the exact preceding result via its continuation.
					if _, _, err := runner.Run(t.Context(), job, source, pages, nil); err == nil || !slices.Equal(calls, []int{2, 2, 4, 2, 2}) {
						t.Errorf("changed cached box accepted or repurchased: %v %v", err, calls)
					}
					changed.Result.Blocks[0].Box = original.Result.Blocks[0].Box
					changed.Result.Blocks[0].Text = "早的明天"
					store.pages[3] = changed
					if _, _, err := runner.Run(t.Context(), job, source, pages, nil); err == nil || !slices.Equal(calls, []int{2, 2, 4, 2, 2}) {
						t.Errorf("changed cached title accepted or repurchased: %v %v", err, calls)
					}
				})
			}
		}
	}
}
