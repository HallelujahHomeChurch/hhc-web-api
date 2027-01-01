package onlinebulletins

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"
)

func completeAttributionFixture(t *testing.T, separator, scenario string) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	prefixRole, prefixFrame := "fixed_label", true
	if scenario == "legal-multiple-speakers" || scenario == "legal-multiple-runs" || strings.HasPrefix(scenario, "merged-multiple-") {
		prefixRole, prefixFrame = "body_editor", false
	}
	source, _, results := splitTitleFixture(t, prefixRole, prefixFrame, true, separator, false, .14)
	page := &source.Pages[2]
	page.Texts[0].Text = "好的明天" + separator + "林小明"
	page.Texts[0].Box.Width = .16
	page.Glyphs = nil
	if scenario == "legal-multiple-speakers" || scenario == "merged-multiple-speakers" || scenario == "merged-multiple-retain-space" {
		page.Texts[0].Text = "好的明天" + separator + "林小明 王子文"
		page.Texts[0].Box.Width = .24
	}
	if scenario == "legal-multiple-runs" || scenario == "merged-multiple-runs" {
		page.Texts = append(page.Texts, GeometryText{Text: "王子文", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .32, Y: .08, Width: .06, Height: .02}})
	}
	if strings.HasPrefix(scenario, "split-source-") {
		page.Texts[0].Text = "好的明天" + separator + "林"
		page.Texts[0].Box.Width = .12
		x := .26
		if parts := strings.Split(scenario, "-"); len(parts) == 4 {
			var err error
			x, err = strconv.ParseFloat(parts[3], 64)
			if err != nil {
				t.Fatal(err)
			}
		}
		page.Texts = append(page.Texts, GeometryText{Text: "小明", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: x, Y: .08, Width: .04, Height: .02}})
	}
	two := strings.HasPrefix(scenario, "two-")
	if two {
		page.Texts = append(page.Texts, GeometryText{Text: "盼望新生" + separator + "王子文", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .55, Y: .08, Width: .16, Height: .02}}, GeometryText{Text: "第二篇正文。", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .55, Y: .25, Width: .24, Height: .02}})
	}
	if scenario == "two-unattributed" || strings.HasPrefix(scenario, "two-no-attribution-") {
		for i := range page.Texts {
			if strings.HasPrefix(page.Texts[i].Text, "盼望新生") {
				page.Texts[i].Text = "盼望新生"
				page.Texts[i].Box.Width = .08
				if scenario != "two-unattributed" {
					page.Texts[i].Text = "另一篇章"
				}
				if strings.HasPrefix(scenario, "two-no-attribution-adjacent-") {
					page.Texts[i].Text = "另一篇"
					page.Texts[i].Box.Width = .06
					page.Texts = append(page.Texts, GeometryText{Text: "章", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .61, Y: .08, Width: .02, Height: .02}})
				}
			}
		}
	}
	if strings.HasPrefix(scenario, "two-adjacent-") {
		for i := range page.Texts {
			if strings.HasPrefix(page.Texts[i].Text, "盼望新生") {
				page.Texts[i].Text = "一篇章" + separator + "王子文"
				page.Texts[i].Box.Width = .14
			}
		}
		page.Texts = append(page.Texts, GeometryText{Text: "另", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .53, Y: .08, Width: .02, Height: .02}})
	}
	for _, text := range page.Texts {
		if text.Box.Y != .08 {
			continue
		}
		for i, r := range []rune(text.Text) {
			if unicode.IsSpace(r) {
				continue
			}
			page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(r), Box: Box{X: text.Box.X + .02*float64(i), Y: text.Box.Y, Width: .02, Height: .02}})
		}
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	results[2].Blocks = nil
	appendBlock := func(role, group string, refs ...RecognitionSourceRange) {
		b := RecognitionBlock{Role: role, Mode: "native", Group: group, SourceIDs: []string{}, SourceRanges: refs}
		if role == "body_title" {
			b.SectionKind = "reflection"
		}
		b.Text, b.Box, _ = recognitionNativeValue(pages[2], b)
		results[2].Blocks = append(results[2].Blocks, b)
	}
	var secondID, speakerTailID, secondPrefixID, secondTailID, secondSpeakerID string
	for _, part := range pages[2].Native {
		if strings.HasPrefix(part.Text, "盼望新生") || strings.HasPrefix(part.Text, "另一篇") || strings.HasPrefix(part.Text, "一篇章") {
			secondID = part.ID
		}
		if part.Text == "小明" {
			speakerTailID = part.ID
		}
		if part.Text == "另" {
			secondPrefixID = part.ID
		}
		if part.Text == "章" {
			secondTailID = part.ID
		}
		if part.Text == "王子文" {
			secondSpeakerID = part.ID
		}
	}
	for _, part := range pages[2].Native {
		ref := func(start, end int) RecognitionSourceRange {
			return RecognitionSourceRange{ID: part.ID, Start: start, End: end}
		}
		switch {
		case strings.HasPrefix(part.Text, "好的明天"):
			appendBlock("body_title", "new-article", ref(0, 4))
			appendBlock("body_separator", "new-article", ref(4, 5))
			switch scenario {
			case "partial-fixed", "partial-credit", "partial-disagreement", "partial-agreement-repaired":
				appendBlock("body_speaker", "new-article", ref(5, 6))
				role := "fixed_label"
				if scenario == "partial-credit" {
					role = "body_editor"
				}
				appendBlock(role, "fixed", ref(6, 8))
			case "gap":
				appendBlock("body_speaker", "new-article", ref(5, 6), ref(7, 8))
				appendBlock("fixed_label", "fixed", ref(6, 7))
			case "split-source-full", "split-source-full-0.256", "split-source-full-0.257", "split-source-full-0.258", "split-source-full-0.263":
				appendBlock("body_speaker", "new-article", ref(5, 6), RecognitionSourceRange{ID: speakerTailID, Start: 0, End: 2})
			case "split-source-partial", "split-source-partial-0.256", "split-source-partial-0.257", "split-source-partial-0.258", "split-source-partial-0.263":
				appendBlock("body_speaker", "new-article", ref(5, 6))
			case "split-speaker-blocks":
				appendBlock("body_speaker", "new-article", ref(5, 6))
				appendBlock("body_speaker", "new-article", ref(6, 8))
			case "merged-multiple-speakers":
				appendBlock("body_speaker", "new-article", ref(5, 8), ref(9, 12))
			case "merged-multiple-retain-space":
				appendBlock("body_speaker", "new-article", ref(5, 12))
			case "merged-multiple-runs":
				appendBlock("body_speaker", "new-article", ref(5, 8), RecognitionSourceRange{ID: secondSpeakerID, Start: 0, End: 3})
			case "legal-multiple-speakers":
				appendBlock("body_speaker", "new-article", ref(5, 8))
				appendBlock("body_speaker", "new-article", ref(9, 12))
			case "split-full":
				appendBlock("body_speaker", "new-article", ref(5, 6), ref(6, 8))
			case "two-merged":
				appendBlock("body_speaker", "new-article", ref(5, 8), RecognitionSourceRange{ID: secondID, Start: 5, End: 8})
			default:
				appendBlock("body_speaker", "new-article", ref(5, 8))
			}
		case scenario == "merged-multiple-runs" && part.ID == secondSpeakerID:
			continue
		case scenario == "legal-multiple-runs" && part.Text == "王子文":
			appendBlock("body_speaker", "new-article", ref(0, 3))
		case part.ID == speakerTailID:
			if strings.HasPrefix(scenario, "split-source-partial") {
				appendBlock("fixed_label", "fixed", ref(0, 2))
			}
		case part.ID == secondPrefixID:
			if scenario == "two-adjacent-leading" {
				appendBlock("fixed_label", "fixed", ref(0, 1))
			}
		case part.ID == secondTailID:
			if scenario == "two-no-attribution-adjacent-tail" {
				appendBlock("fixed_label", "fixed", ref(0, 1))
			}
		case part.ID == secondID:
			if strings.HasPrefix(scenario, "two-no-attribution-") {
				switch scenario {
				case "two-no-attribution-gap":
					appendBlock("body_title", "second-article", ref(0, 1), ref(2, 4))
					appendBlock("fixed_label", "fixed", ref(1, 2))
				case "two-no-attribution-leading":
					appendBlock("body_title", "second-article", ref(1, 4))
					appendBlock("fixed_label", "fixed", ref(0, 1))
				case "two-no-attribution-tail":
					appendBlock("body_title", "second-article", ref(0, 3))
					appendBlock("fixed_label", "fixed", ref(3, 4))
				case "two-no-attribution-contiguous":
					appendBlock("body_title", "second-article", ref(0, 2), ref(2, 4))
				case "two-no-attribution-adjacent-tail":
					appendBlock("body_title", "second-article", ref(0, 3))
				case "two-no-attribution-adjacent-full":
					appendBlock("body_title", "second-article", ref(0, 3), RecognitionSourceRange{ID: secondTailID, Start: 0, End: 1})
				}
				continue
			}
			if strings.HasPrefix(scenario, "two-adjacent-") {
				if scenario == "two-adjacent-full" {
					appendBlock("body_title", "second-article", RecognitionSourceRange{ID: secondPrefixID, Start: 0, End: 1}, ref(0, 3))
				} else {
					appendBlock("body_title", "second-article", ref(0, 3))
				}
				appendBlock("body_separator", "second-article", ref(3, 4))
				appendBlock("body_speaker", "second-article", ref(4, 7))
				continue
			}
			if scenario == "two-title-leading" {
				appendBlock("body_title", "second-article", ref(1, 4))
			} else if scenario == "two-title-gap" {
				appendBlock("body_title", "second-article", ref(0, 1), ref(2, 4))
			} else {
				appendBlock("body_title", "second-article", ref(0, 4))
			}
			if scenario == "two-unattributed" {
				continue
			}
			if scenario == "two-merged" || scenario == "two-no-speaker" || scenario == "two-separator-fixed" {
				appendBlock("fixed_label", "fixed", ref(4, 5))
			} else {
				appendBlock("body_separator", "second-article", ref(4, 5))
			}
			switch scenario {
			case "two-merged":
			case "two-no-speaker":
				appendBlock("fixed_label", "fixed", ref(5, 8))
			case "two-partial":
				appendBlock("body_speaker", "second-article", ref(5, 6))
				appendBlock("body_editor", "fixed", ref(6, 8))
			default:
				appendBlock("body_speaker", "second-article", ref(5, 8))
			}
			if scenario == "two-title-gap" {
				appendBlock("fixed_label", "fixed", ref(1, 2))
			} else if scenario == "two-title-leading" {
				appendBlock("fixed_label", "fixed", ref(0, 1))
			}
		default:
			group := "new-article"
			if part.Text == "第二篇正文。" {
				group = "second-article"
			}
			appendBlock("body_paragraph", group, ref(0, len([]rune(part.Text))))
		}
	}
	return source, pages, results
}

func TestCompleteNativeAttributionBlindReads(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, scenario := range []string{"full", "split-full", "partial-fixed", "partial-credit", "gap", "two-full", "two-merged", "two-no-speaker", "two-separator-fixed", "two-partial", "split-source-full", "split-source-partial", "two-unattributed", "partial-disagreement", "partial-agreement-repaired", "split-speaker-blocks", "legal-multiple-speakers", "split-source-partial-0.256", "split-source-partial-0.257", "split-source-partial-0.258", "split-source-partial-0.263", "split-source-full-0.256", "split-source-full-0.257", "split-source-full-0.258", "split-source-full-0.263", "two-title-gap", "two-title-leading", "legal-multiple-runs", "merged-multiple-speakers", "merged-multiple-retain-space", "merged-multiple-runs", "two-no-attribution-gap", "two-no-attribution-leading", "two-no-attribution-tail", "two-no-attribution-contiguous", "two-no-attribution-adjacent-tail", "two-no-attribution-adjacent-full", "two-adjacent-leading", "two-adjacent-full"} {
			t.Run(fmt.Sprintf("%s/%s", sep, scenario), func(t *testing.T) {
				source, pages, results := completeAttributionFixture(t, sep, scenario)
				calls := make([]int, 5)
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var payload struct {
						Input []struct {
							Content []struct {
								Text string `json:"text"`
							} `json:"content"`
						} `json:"input"`
					}
					var input struct {
						Page int `json:"page"`
					}
					if json.NewDecoder(r.Body).Decode(&payload) != nil || json.Unmarshal([]byte(strings.TrimPrefix(payload.Input[0].Content[0].Text, "SOURCE DATA:\n")), &input) != nil || input.Page < 1 || input.Page > 5 {
						t.Error("invalid page request")
						return
					}
					calls[input.Page-1]++
					proposal := results[input.Page-1]
					proposal.Blocks = slices.Clone(proposal.Blocks)
					for i := range proposal.Blocks {
						block := &proposal.Blocks[i]
						if input.Page == 3 && block.Role == "fixed_label" && (scenario == "partial-disagreement" || scenario == "partial-agreement-repaired") && (calls[2] == 2 || calls[2] == 3 || scenario == "partial-agreement-repaired" && calls[2] == 4) {
							block.Role = "body_editor"
						}
						block.Text, block.Box = "", Box{}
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
				store := &recognitionMemoryStore{pages: map[int]RecognitionCheckpoint{}}
				runner := RecognitionRunner{Client: client, Store: store, Assets: validDocument(5).LayoutManifest.Assets, RendererVersion: "v13"}
				for range 2 {
					candidate, issues, err := runner.Run(t.Context(), job, source, pages, nil)
					if scenario == "partial-disagreement" {
						if !errors.Is(err, ErrRecognition) || calls[2] != 4 || len(store.pages) != 2 {
							t.Fatal("inconsistent roles verified", calls, len(store.pages), err)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					first := candidate.Document.Components[2].BodySection
					blocking := func(body *BodySection) bool {
						return slices.ContainsFunc(issues, func(i ReviewIssue) bool {
							return i.Code == "ambiguous_body_heading" && i.BlockID == body.Title.ID && i.Blocking
						})
					}
					badFirst := scenario == "partial-fixed" || scenario == "partial-credit" || scenario == "gap" || scenario == "two-merged" || strings.HasPrefix(scenario, "split-source-partial") || scenario == "partial-agreement-repaired" || scenario == "split-speaker-blocks" || strings.HasPrefix(scenario, "merged-multiple-")
					if badFirst && (!blocking(first) || privateBlockText(first.Title) != "好的明天") {
						t.Errorf("incomplete first attribution verified: %s %v %v", privateBlockText(first.Title), first.Contributors, issues)
					}
					if !badFirst && len(first.Contributors) == 1 && privateBlockText(first.Contributors[0].Name) != "林小明" {
						t.Errorf("legitimate first speaker altered: %v", first.Contributors)
					}
					if (scenario == "full" || scenario == "split-full" || strings.HasPrefix(scenario, "split-source-full")) && (blocking(first) || privateBlockText(first.Title) != "美好的明天") {
						t.Errorf("legal complete attribution blocked: %s %v", privateBlockText(first.Title), issues)
					}
					if (scenario == "legal-multiple-speakers" || scenario == "legal-multiple-runs") && (blocking(first) || len(first.Contributors) != 2 || privateBlockText(first.Contributors[0].Name) != "林小明" || privateBlockText(first.Contributors[1].Name) != "王子文") {
						t.Errorf("explicit separate names lost or blocked: %v %v", first.Contributors, issues)
					}
					if strings.HasPrefix(scenario, "two-") {
						second := candidate.Document.Components[3].BodySection
						want := scenario != "two-full" && scenario != "two-unattributed" && scenario != "two-no-attribution-contiguous" && scenario != "two-adjacent-full" && scenario != "two-no-attribution-adjacent-full"
						if blocking(second) != want {
							t.Errorf("second article attribution review=%t, want=%t: %v", blocking(second), want, issues)
						}
					}
					wantCalls := []int{2, 2, 2, 2, 2}
					if scenario == "partial-agreement-repaired" {
						wantCalls[2] = 4
					}
					if !slices.Equal(calls, wantCalls) {
						t.Fatal("cache repurchased", calls)
					}
				}
				old := store.pages[3]
				old.ProtocolSHA256 = previousHeadingCoverageRecognitionProtocol
				store.pages[3] = old
				before := slices.Clone(calls)
				if _, _, err = runner.Run(t.Context(), job, source, pages, nil); err == nil || !slices.Equal(calls, before) {
					t.Fatal("old attribution proof accepted", calls, err)
				}
			})
		}
	}
}
