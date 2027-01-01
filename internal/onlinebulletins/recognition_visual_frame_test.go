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

func visualFrameFixture(t *testing.T, separator, space, role string, pureVisual bool) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult) {
	t.Helper()
	mode := "full"
	if pureVisual {
		mode = "none"
	}
	source, _, inside, _ := visualWordBoundaryFixture(t, separator, space, mode)
	block := &inside[2].Blocks[3]
	block.Role = role
	if pureVisual {
		block.Box.Y = .28
	}
	source.Pages[2].Frames = append(source.Pages[2].Frames, GeometryFrame{Element: "bodyHeadingFrame", Box: block.Box})
	if role == "body_subtitle" {
		source.Pages[2].Texts = append(source.Pages[2].Texts, GeometryText{Text: "這是內文。", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .14, Y: .32, Width: .10, Height: .02}})
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	if role == "body_subtitle" {
		part := pages[2].Native[len(pages[2].Native)-1]
		inside[2].Blocks = append(inside[2].Blocks, RecognitionBlock{Role: "body_paragraph", Group: block.Group, Mode: "native", SourceIDs: []string{part.ID}, Text: part.Text, Box: part.Box})
	}
	outside := slices.Clone(inside)
	outside[2].Blocks = slices.Clone(inside[2].Blocks)
	if pureVisual {
		outside[2].Blocks[3].Box.Y = .48
	} else {
		outside[2].Blocks[3].Box.Width = .12
	}
	return source, pages, inside, outside
}

func checkVisualFrame(t *testing.T, candidate DocumentCandidate, issues []ReviewIssue, wantTopic, wantReview, verified bool) {
	t.Helper()
	if candidate.Document == nil {
		t.Fatal("missing document")
	}
	body := candidate.Document.Components[2].BodySection
	block := body.Blocks[0]
	if body.Subtitle != nil {
		block = *body.Subtitle
	}
	projection, err := ProjectMemberContent(*candidate.Document)
	if err != nil {
		t.Fatal(err)
	}
	review := slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
		return issue.Code == "topic_frame_unverified" && issue.BlockID == block.ID && issue.Blocking && issue.SourcePage == 3
	})
	visualReview := slices.ContainsFunc(issues, func(issue ReviewIssue) bool { return issue.Code == "recognition_visual_verification_required" })
	if block.Sentences[0].Source.FramedTopic != wantTopic || slices.Contains(projection.TopicBlockIDs, block.ID) != wantTopic || review != wantReview || visualReview == verified {
		t.Errorf("frame outcome: want topic=%t review=%t verified=%t, got projected=%v issues=%v", wantTopic, wantReview, verified, projection.TopicBlockIDs, issues)
	}
	if verified && (ValidateReview(issues, nil) != nil) != wantReview {
		t.Errorf("empty acceptance did not match frame review: %v", issues)
	}
}

func TestVisualFrameBlindAgreement(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			for _, mode := range []string{"topic", "paragraph", "subtitle", "pure-topic"} {
				t.Run(fmt.Sprintf("%s/%U/%s", separator, []rune(space)[0], mode), func(t *testing.T) {
					role := "body_topic"
					if mode == "paragraph" || mode == "subtitle" {
						role = "body_" + mode
					}
					source, pages, inside, outside := visualFrameFixture(t, separator, space, role, mode == "pure-topic")
					for i, proposal := range [][]RecognitionResult{inside, outside} {
						candidate, issues, err := assembleRecognition(source, pages, proposal, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
						if err != nil {
							t.Fatal(err)
						}
						checkVisualFrame(t, candidate, issues, i == 0 && role == "body_topic", i == 1 && role == "body_topic" || i == 0 && role != "body_topic", false)
					}
					verifyPersistentDisagreement(t, pages[2], inside[2], outside[2])
					nearby := slices.Clone(inside)
					nearby[2].Blocks = slices.Clone(inside[2].Blocks)
					nearby[2].Blocks[3].Box.Width = .101
					for _, reverse := range []bool{false, true} {
						first, second := inside, nearby
						if reverse {
							first, second = second, first
						}
						verifyAttributionReads(t, source, pages, first, second, func(_ int, candidate DocumentCandidate, issues []ReviewIssue) {
							checkVisualFrame(t, candidate, issues, role == "body_topic", role != "body_topic", true)
						})
					}
				})
			}
		}
	}
}

func TestVisualFrameRunnerRepairAndCache(t *testing.T) {
	for _, mode := range []string{"topic", "paragraph", "subtitle", "pure-topic"} {
		for _, reverse := range []bool{false, true} {
			for _, resolved := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/reverse=%t/resolved=%t", mode, reverse, resolved), func(t *testing.T) {
					role := "body_topic"
					if mode == "paragraph" || mode == "subtitle" {
						role = "body_" + mode
					}
					source, pages, inside, outside := visualFrameFixture(t, "～", " ", role, mode == "pure-topic")
					first, second := inside, outside
					if reverse {
						first, second = second, first
					}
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
						proposal := first[index]
						if input.Page == 3 && (calls[index] == 2 || calls[index] == 3 || resolved && calls[index] == 4) {
							proposal = second[index]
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
								t.Errorf("replay=%d disagreement advanced or repurchased: calls=%v phase=%s err=%v", replay, calls, checkpoint.Phase, err)
							}
							continue
						}
						if err != nil || candidate.Document == nil || !ValidRecognitionEvidence(candidate.Recognition, *candidate.Document) || !slices.Equal(calls, []int{2, 2, 4, 2, 2}) {
							t.Fatalf("replay=%d independently confirmed repair rejected or repurchased: calls=%v err=%v", replay, calls, err)
						}
						checkVisualFrame(t, candidate, issues, reverse && role == "body_topic", reverse == (role != "body_topic"), true)
					}
					if !resolved {
						return
					}
					original := store.pages[3]
					changed := original
					changed.Result.Blocks = slices.Clone(original.Result.Blocks)
					changed.Result.Blocks[3].Box = first[2].Blocks[3].Box
					store.pages[3] = changed
					before := slices.Clone(calls)
					if _, _, err := runner.Run(t.Context(), job, source, pages, nil); err == nil || !slices.Equal(calls, before) {
						t.Errorf("cached frame change accepted or repurchased: %v %v", err, calls)
					}
				})
			}
		}
	}
}
