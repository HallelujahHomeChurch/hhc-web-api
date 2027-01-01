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

func firstSpeakerSpaceFixture(t *testing.T, sep, space string) (GeometryDocument, []RecognitionPage, []RecognitionResult, []RecognitionResult) {
	t.Helper()
	source, _, full := completeAttributionFixture(t, sep, "two-full")
	page := &source.Pages[2]
	for i := range page.Texts {
		part := &page.Texts[i]
		if strings.HasPrefix(part.Text, "好的明天") {
			part.Text = "好的明天" + sep + space + "林小明"
			part.Box.Width = .18
		}
	}
	for i := 5; i < 8; i++ {
		page.Glyphs[i].Box.X += .02
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	b := &full[2].Blocks[2]
	b.SourceRanges[0].End = 9
	b.Text, b.Box, _ = recognitionNativeValue(pages[2], *b)
	skip := slices.Clone(full)
	skip[2].Blocks = slices.Clone(skip[2].Blocks)
	b = &skip[2].Blocks[2]
	b.SourceRanges = slices.Clone(b.SourceRanges)
	b.SourceRanges[0].Start = 6
	b.Text, b.Box, _ = recognitionNativeValue(pages[2], *b)
	fullHash, fullOK := recognitionSemanticSHA256(pages[2], full[2])
	skipHash, skipOK := recognitionSemanticSHA256(pages[2], skip[2])
	if !fullOK || !skipOK || fullHash != skipHash {
		t.Fatalf("same visible speaker ownership differed: %t %t %s %s", fullOK, skipOK, fullHash, skipHash)
	}
	return source, pages, full, skip
}

func TestPairAudit(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, space := range []string{" ", "\u3000", "\u00a0"} {
			for _, reverse := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%U/reverse=%t", sep, []rune(space)[0], reverse), func(t *testing.T) {
					source, pages, full, skip := firstSpeakerSpaceFixture(t, sep, space)
					if reverse {
						full, skip = skip, full
					}
					verifyAttributionReads(t, source, pages, full, skip, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
						body := candidate.Document.Components[2].BodySection
						blocked := slices.ContainsFunc(issues, func(i ReviewIssue) bool {
							return i.Code == "ambiguous_body_heading" && i.BlockID == body.Title.ID && i.Blocking
						})
						if privateBlockText(body.Title) != "美好的明天" || blocked {
							t.Errorf("replay=%d title=%q blocked=%t issues=%v", replay, privateBlockText(body.Title), blocked, issues)
						}
						if len(body.Contributors) != 1 || privateBlockText(body.Contributors[0].Name) != space+"林小明" {
							t.Errorf("replay=%d raw speaker whitespace changed: %v", replay, body.Contributors)
						}
					})
				})
			}
		}
	}
}

func TestPairAuditMissingVisibleSpeaker(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		t.Run(sep, func(t *testing.T) {
			source, pages, _, skip := firstSpeakerSpaceFixture(t, sep, " ")
			speaker := &skip[2].Blocks[2]
			missing := speaker.SourceRanges[0]
			missing.End = missing.Start + 1
			speaker.SourceRanges[0].Start++
			skip[2].Blocks = append(skip[2].Blocks, RecognitionBlock{Role: "fixed_label", Group: "fixed", Mode: "native", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{missing}})
			verifySpeakerGeometryResult(t, source, pages, skip, []string{"小明"}, false, true)
		})
	}
}

func firstSpeakerRowFixture(t *testing.T, sep string, x, y float64) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	source, _, results := splitTitleFixture(t, "fixed_label", true, true, sep, false, .14)
	for i := range source.Pages[1].Texts {
		if source.Pages[1].Texts[i].Text == "美" {
			source.Pages[1].Texts[i].FontSize = 18
		}
	}
	page := &source.Pages[2]
	page.Texts[0].Text = "好的明天" + sep
	page.Texts[0].FontSize = 18
	page.Texts[0].Box.Width, page.Texts[0].Box.Height = .10, .03
	page.Frames[0].Box.Height = .03
	page.Texts = append(page.Texts, GeometryText{Text: "林小明", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: x, Y: y, Width: .06, Height: .02}})
	page.Glyphs = nil
	for _, part := range page.Texts {
		if part.Box.Y >= .2 {
			continue
		}
		for i, point := range []rune(part.Text) {
			page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: part.Box.X + .02*float64(i), Y: part.Box.Y, Width: .02, Height: part.Box.Height}})
		}
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	results[2].Blocks = nil
	for _, part := range pages[2].Native {
		ref := RecognitionSourceRange{ID: part.ID, End: len([]rune(part.Text))}
		if part.Text == "好的明天"+sep {
			titleRef, sepRef := ref, ref
			titleRef.End, sepRef.Start = 4, 4
			results[2].Blocks = append(results[2].Blocks,
				RecognitionBlock{Role: "body_title", SectionKind: "reflection", Group: "new-article", Mode: "native", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{titleRef}},
				RecognitionBlock{Role: "body_separator", Group: "new-article", Mode: "native", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{sepRef}})
			continue
		}
		role := "body_paragraph"
		if part.Text == "林小明" {
			role = "body_speaker"
		}
		results[2].Blocks = append(results[2].Blocks, RecognitionBlock{Role: role, Group: "new-article", Mode: "native", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{ref}})
	}
	return source, pages, results
}

func TestFirstSpeakerSourceLine(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, x := range []float64{.24, .55} {
			for _, y := range []float64{.08, .092, .096, .106} {
				t.Run(fmt.Sprintf("%s/%.3f/%.3f", sep, x, y), func(t *testing.T) {
					source, pages, results := firstSpeakerRowFixture(t, sep, x, y)
					// A matching source row does not make a distant column contiguous.
					wantReview := y >= .096 || x == .55
					wantTitle := "美好的明天"
					if wantReview {
						wantTitle = "好的明天"
					}
					verifyAttributionReads(t, source, pages, results, results, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
						body := candidate.Document.Components[2].BodySection
						blocked := slices.ContainsFunc(issues, func(i ReviewIssue) bool {
							return i.Code == "ambiguous_body_heading" && i.BlockID == body.Title.ID && i.Blocking
						})
						if privateBlockText(body.Title) != wantTitle || blocked != wantReview {
							t.Errorf("replay=%d title=%q review=%t want=%q/%t issues=%v", replay, privateBlockText(body.Title), blocked, wantTitle, wantReview, issues)
						}
						if len(body.Contributors) != 1 || privateBlockText(body.Contributors[0].Name) != "林小明" {
							t.Errorf("speaker text changed: %v", body.Contributors)
						}
					})
				})
			}
		}
	}
}

func TestRecognitionRunnerRejectsColdSourceLine(t *testing.T) {
	for _, bad := range []struct {
		name  string
		value func(int) int
	}{{"missing", func(int) int { return 0 }}, {"wrong-in-range", func(int) int { return 2 }}, {"negative", func(int) int { return -1 }}, {"out-of-range", func(n int) int { return n + 1 }}} {
		t.Run(bad.name, func(t *testing.T) {
			source, pages, results := completeAttributionFixture(t, "～", "two-full")
			// The final page proves the entire batch is checked before page one.
			last := &pages[len(pages)-1]
			if last.Native[0].SourceLine != 1 || len(last.Native) < 2 {
				t.Fatal("invalid cold preflight fixture")
			}
			last.Native[0].SourceLine = bad.value(len(last.Native))
			calls := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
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
				proposal := results[input.Page-1]
				proposal.Blocks = slices.Clone(proposal.Blocks)
				for i := range proposal.Blocks {
					proposal.Blocks[i].Text, proposal.Blocks[i].Box = "", Box{}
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
			store := &progressRecognitionStore{recognitionMemoryStore: recognitionMemoryStore{pages: map[int]RecognitionCheckpoint{}}}
			runner := RecognitionRunner{Client: client, Store: store, Assets: validDocument(5).LayoutManifest.Assets, RendererVersion: "v13"}
			_, _, err = runner.Run(t.Context(), job, source, pages, nil)
			if err == nil || calls != 0 || store.loads != 0 || store.attempts != 0 || len(store.pages) != 0 || len(store.events) != 0 {
				t.Errorf("invalid cold line: requests=%d reads=%d writes=%d pages=%d progress=%v err=%v", calls, store.loads, store.attempts, len(store.pages), store.events, err)
			}
		})
	}
}
