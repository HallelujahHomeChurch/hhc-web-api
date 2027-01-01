package onlinebulletins

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
)

func visualWordBoundaryFixture(t *testing.T, separator, space, mode string) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult) {
	t.Helper()
	source, _, whole, _, _, _ := proseSegmentationFixture(t, separator, space, false, false, false)
	page := &source.Pages[2]
	if mode != "full" {
		page.Glyphs = slices.DeleteFunc(page.Glyphs, func(g GeometryGlyph) bool { return g.Box.Y == .2 })
		if mode == "none" {
			page.Texts = page.Texts[:1]
		} else {
			part := &page.Texts[1]
			part.Text = "IN XX"
			part.Box.Width = .16
			for i, point := range []rune(part.Text) {
				if !unicode.IsSpace(point) {
					x := .14 + .02*float64(i)
					if i >= 3 {
						x += .06
					}
					page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: x, Y: .2, Width: .02, Height: .02}})
				}
			}
		}
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	block := &whole[2].Blocks[3]
	block.Mode, block.Text = "visual", "IN"+space+"ME"
	block.Box = Box{X: .14, Y: .2, Width: .10, Height: .02}
	switch mode {
	case "none":
		block.SourceIDs = []string{}
	case "mixed":
		id := block.SourceIDs[0]
		block.SourceIDs = []string{}
		block.SourceRanges = []RecognitionSourceRange{{ID: id, End: 2}}
		other := RecognitionBlock{Role: "fixed_label", Group: "fixed", Mode: "native", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: id, Start: 3, End: 5}}}
		other.Text, other.Box, _ = recognitionNativeValue(pages[2], other)
		whole[2].Blocks = append(whole[2].Blocks, other)
	}
	split := slices.Clone(whole)
	split[2].Blocks = slices.Clone(whole[2].Blocks)
	split[2].Blocks[3].Text = "INME"
	return source, pages, whole, split
}

func testVisualWordBoundary(t *testing.T, mode string) {
	t.Helper()
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			t.Run(fmt.Sprintf("%s/%U", separator, []rune(space)[0]), func(t *testing.T) {
				source, pages, whole, split := visualWordBoundaryFixture(t, separator, space, mode)
				for _, proposal := range [][]RecognitionResult{whole, split} {
					candidate, issues, err := assembleRecognition(source, pages, proposal, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
					if err != nil {
						t.Fatal("direct visual assembly:", err)
					}
					body := candidate.Document.Components[2].BodySection
					if privateBlockText(body.Blocks[0]) != proposal[2].Blocks[3].Text || !slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
						return issue.ComponentID == candidate.Document.Components[2].ID && issue.Code == "recognition_visual_verification_required" && issue.Blocking
					}) {
						t.Fatal("direct assembly lost unverified visual text or its review", issues)
					}
				}
				verifyPersistentDisagreement(t, pages[2], whole[2], split[2])
				// Independent agreement on the exact visual string still authorizes the existing gate.
				for _, proposal := range [][]RecognitionResult{whole, split} {
					var reference []byte
					verifyAttributionReads(t, source, pages, proposal, proposal, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
						if privateBlockText(candidate.Document.Components[2].BodySection.Blocks[0]) != proposal[2].Blocks[3].Text || slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
							return issue.Code == "recognition_visual_verification_required"
						}) {
							t.Fatal("agreed visual reading did not clear its specific verification issue", issues)
						}
						raw, _ := json.Marshal(candidate.Document)
						if reference == nil {
							reference = raw
						} else if string(raw) != string(reference) {
							t.Fatal("agreed visual cache changed the document")
						}
					})
				}
			})
		}
	}
}

func TestReplayVisual(t *testing.T) {
	testVisualWordBoundary(t, "full")
}

func TestVisualMixed(t *testing.T) {
	testVisualWordBoundary(t, "mixed")
}

func TestVisualOnly(t *testing.T) {
	testVisualWordBoundary(t, "none")
}

// Persist failures as well as successful checkpoints, like the real runner store.
type visualBoundaryStore struct {
	recognitionMemoryStore
}

func (s *visualBoundaryStore) SaveRecognitionCheckpoint(ctx context.Context, job ExtractionJob, checkpoint RecognitionCheckpoint, now time.Time) error {
	if err := s.recognitionMemoryStore.SaveRecognitionCheckpoint(ctx, job, checkpoint, now); err != nil {
		return err
	}
	s.pages[checkpoint.Page] = checkpoint
	return nil
}

func TestVisualDisagreementRunnerDoesNotClearOrRepurchase(t *testing.T) {
	for _, mode := range []string{"full", "mixed", "none"} {
		for _, resolved := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/resolved=%t", mode, resolved), func(t *testing.T) {
				source, pages, whole, split := visualWordBoundaryFixture(t, "～", " ", mode)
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
					proposal := whole[index]
					if input.Page == 3 && (calls[index] == 2 || calls[index] == 3 || resolved && calls[index] == 4) {
						proposal = split[index]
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
				if resolved {
					// Visual confirmation must leave unrelated font review requirements intact.
					runner.FontCoverage = FontCoverage{}
				}
				for replay := range 2 {
					candidate, issues, err := runner.Run(t.Context(), job, source, pages, nil)
					checkpoint := store.pages[3]
					if !resolved {
						if err == nil || candidate.Document != nil || checkpoint.Phase == "verified" || checkpoint.ErrorCode != "recognition_failed" || !slices.Equal(calls, []int{2, 2, 4, 0, 0}) {
							t.Errorf("replay=%d disputed visual page advanced or repurchased: calls=%v checkpoint=%+v err=%v", replay, calls, checkpoint, err)
						}
						continue
					}
					if err != nil || candidate.Document == nil || !ValidRecognitionEvidence(candidate.Recognition, *candidate.Document) || !slices.Equal(calls, []int{2, 2, 4, 2, 2}) {
						t.Fatalf("replay=%d independently confirmed repair rejected or repurchased: calls=%v err=%v", replay, calls, err)
					}
					body := candidate.Document.Components[2].BodySection.Blocks[0]
					if privateBlockText(body) != "INME" || slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
						return issue.Code == "recognition_visual_verification_required"
					}) || !slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
						return issue.BlockID == body.ID && issue.Code == "unknown_font_role" && issue.Blocking
					}) {
						t.Fatal("visual repair did not retain the separate blocking font review", issues)
					}
				}
			})
		}
	}
}
