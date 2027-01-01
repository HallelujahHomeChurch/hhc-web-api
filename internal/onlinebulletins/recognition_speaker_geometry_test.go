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

// The printed glyphs are identical across all five source/range representations.
func speakerGeometryFixture(t *testing.T, sep, representation string, origin, rightX, padding float64) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	source, _, results := completeAttributionFixture(t, sep, "legal-multiple-runs")
	page := &source.Pages[2]
	joined := strings.HasPrefix(representation, "same-")
	printed := strings.Contains(representation, "printed")
	trailing := representation == "cross-printed-trailing-separate"
	var texts []GeometryText
	for _, part := range page.Texts {
		if part.Box.Y == .08 {
			switch {
			case part.Text == "王子文":
				if joined {
					continue
				}
				part.Box.X = rightX + padding
				part.Box.Width -= padding
				if printed && !trailing {
					part.Text = " " + part.Text
				}
			default:
				part.Box.X = origin
				if trailing {
					part.Text += " "
				}
				if joined {
					if printed {
						part.Text += " "
					}
					part.Text += "王子文"
					part.Box.Width = rightX + .06 - origin
				}
			}
		}
		texts = append(texts, part)
	}
	page.Texts = texts
	for i := range page.Frames {
		page.Frames[i].Box.X += origin - .14
	}
	for i := range page.Glyphs {
		glyph := &page.Glyphs[i]
		if i >= 8 {
			glyph.Box.X = rightX + .02*float64(i-8)
		} else {
			glyph.Box.X = origin + .02*float64(i)
		}
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	var titleID, secondID string
	for _, part := range pages[2].Native {
		if strings.HasPrefix(part.Text, "好的明天") {
			titleID = part.ID
			if len(part.Characters) != len([]rune(part.Text)) {
				t.Fatal("missing trusted title/speaker glyphs", part)
			}
		} else if strings.TrimSpace(part.Text) == "王子文" {
			secondID = part.ID
			if len(part.Characters) != len([]rune(part.Text)) {
				t.Fatal("missing trusted second speaker glyphs", part)
			}
		}
	}
	if titleID == "" || !joined && secondID == "" {
		t.Fatal("missing native source", pages[2].Native)
	}
	results[2].Blocks = nil
	add := func(role string, refs ...RecognitionSourceRange) {
		block := RecognitionBlock{Role: role, Mode: "native", Group: "new-article", SourceIDs: []string{}, SourceRanges: refs}
		if role == "body_title" {
			block.SectionKind = "reflection"
		}
		var ok bool
		block.Text, block.Box, ok = recognitionNativeValue(pages[2], block)
		if !ok {
			t.Fatal("invalid fixture reference", refs)
		}
		results[2].Blocks = append(results[2].Blocks, block)
	}
	add("body_title", RecognitionSourceRange{ID: titleID, Start: 0, End: 4})
	add("body_separator", RecognitionSourceRange{ID: titleID, Start: 4, End: 5})
	first := RecognitionSourceRange{ID: titleID, Start: 5, End: 8}
	second := RecognitionSourceRange{ID: secondID, Start: 0, End: 3}
	if !joined && printed {
		if trailing {
			first.End++
		} else {
			second.End++
		}
	}
	if joined {
		second = RecognitionSourceRange{ID: titleID, Start: 8, End: 11}
		if printed {
			second.Start, second.End = 9, 12
		}
	}
	switch representation {
	case "same-merged-whole", "same-printed-merged-whole":
		add("body_speaker", RecognitionSourceRange{ID: titleID, Start: 5, End: second.End})
	case "same-merged-ranges", "cross-merged", "same-printed-merged-ranges":
		add("body_speaker", first, second)
	case "same-separate", "cross-separate", "same-printed-separate", "same-printed-left-separate", "same-printed-right-separate", "cross-printed-separate", "cross-printed-trailing-separate":
		if representation == "same-printed-left-separate" {
			first.End++
		} else if representation == "same-printed-right-separate" {
			second.Start--
		}
		add("body_speaker", first)
		add("body_speaker", second)
	case "same-omitted", "cross-omitted", "same-printed-omitted":
		add("body_speaker", first)
		add("fixed_label", second)
	default:
		t.Fatal("unknown representation", representation)
	}
	for _, part := range pages[2].Native {
		if part.ID != titleID && part.ID != secondID {
			add("body_paragraph", RecognitionSourceRange{ID: part.ID, Start: 0, End: len([]rune(part.Text))})
		}
	}
	return source, pages, results
}

func verifySpeakerGeometry(t *testing.T, sep, representation string, origin, rightX, padding float64, wantReview bool) {
	t.Helper()
	source, pages, results := speakerGeometryFixture(t, sep, representation, origin, rightX, padding)
	wantNames := []string{"林小明王子文"}
	if strings.HasSuffix(representation, "separate") {
		wantNames = []string{"林小明", "王子文"}
	} else if strings.HasSuffix(representation, "omitted") {
		wantNames = []string{"林小明"}
	} else if representation == "same-printed-merged-whole" || representation == "same-printed-merged-ranges" {
		wantNames = []string{"林小明 王子文"}
	}

	verifySpeakerGeometryResult(t, source, pages, results, wantNames, strings.Contains(representation, "printed") && strings.HasSuffix(representation, "separate"), wantReview)
}

func verifySpeakerGeometryResult(t *testing.T, source GeometryDocument, pages []RecognitionPage, results []RecognitionResult, wantNames []string, trimNames, wantReview bool) {
	t.Helper()
	verifyAttributionReads(t, source, pages, results, results, func(replay int, candidate DocumentCandidate, issues []ReviewIssue) {
		body := candidate.Document.Components[2].BodySection
		blocked := slices.ContainsFunc(issues, func(i ReviewIssue) bool {
			return i.Code == "ambiguous_body_heading" && i.BlockID == body.Title.ID && i.Blocking
		})
		if blocked != wantReview {
			t.Errorf("replay=%d: review=%t want=%t: %v", replay, blocked, wantReview, issues)
		}
		var names []string
		for _, c := range body.Contributors {
			name := privateBlockText(c.Name)
			if trimNames {
				name = strings.TrimSpace(name)
			}
			names = append(names, name)
		}
		if !slices.Equal(names, wantNames) || privateBlockText(body.Title) != "好的明天" {
			t.Errorf("source text or proposed name partition changed: %q %v", privateBlockText(body.Title), names)
		}
	})
}

func verifyAttributionReads(t *testing.T, source GeometryDocument, pages []RecognitionPage, firstRead, secondRead []RecognitionResult, check func(int, DocumentCandidate, []ReviewIssue)) {
	t.Helper()
	verifyAttributionReadSequence(t, source, pages, firstRead, secondRead, []int{2, 2, 2, 2, 2}, check)
}

func verifyAttributionReadSequence(t *testing.T, source GeometryDocument, pages []RecognitionPage, firstRead, secondRead []RecognitionResult, wantCalls []int, check func(int, DocumentCandidate, []ReviewIssue)) {
	t.Helper()
	calls := make([]int, len(pages))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Input []struct {
				Content []struct{ Text string } `json:"content"`
			} `json:"input"`
		}
		var input struct{ Page int }
		if json.NewDecoder(r.Body).Decode(&request) != nil || json.Unmarshal([]byte(strings.TrimPrefix(request.Input[0].Content[0].Text, "SOURCE DATA:\n")), &input) != nil || input.Page < 1 || input.Page > len(pages) {
			t.Error("invalid page request")
			return
		}
		calls[input.Page-1]++
		proposal := firstRead[input.Page-1]
		if calls[input.Page-1] >= 2 {
			proposal = secondRead[input.Page-1]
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
	store := &recognitionMemoryStore{pages: map[int]RecognitionCheckpoint{}}
	runner := RecognitionRunner{Client: client, Store: store, Assets: validDocument(5).LayoutManifest.Assets, RendererVersion: "v13"}
	for replay := range 2 {
		candidate, issues, err := runner.Run(t.Context(), job, source, pages, nil)
		if err != nil {
			t.Fatal(err)
		}
		check(replay, candidate, issues)
		if !slices.Equal(calls, wantCalls) {
			t.Fatal("cache repurchased", calls)
		}
	}
	old := store.pages[3]
	old.ProtocolSHA256 = previousReservationRecognitionProtocol
	store.pages[3] = old
	before := slices.Clone(calls)
	if _, _, err := runner.Run(t.Context(), job, source, pages, nil); err == nil || !slices.Equal(calls, before) {
		t.Errorf("old geometry proof accepted or repurchased: %v %v", err, calls)
	}
}

func TestSameGlyphs(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, rightX := range []float64{.301, .309, .310, .311, .320} {
			for _, representation := range []string{"cross-merged", "cross-separate", "same-merged-ranges", "same-merged-whole", "same-separate"} {
				t.Run(fmt.Sprintf("%s/%.3f/%s", sep, rightX, representation), func(t *testing.T) {
					separated := rightX >= .310
					verifySpeakerGeometry(t, sep, representation, .14, rightX, 0, separated != strings.HasSuffix(representation, "separate"))
				})
			}
		}
	}
}

func TestTranslate(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for i := range 12 {
			for _, representation := range []string{"cross-merged", "cross-separate", "same-merged-ranges", "same-merged-whole", "same-separate"} {
				shift := .013 * float64(i)
				t.Run(fmt.Sprintf("%s/shift=%.3f/%s", sep, shift, representation), func(t *testing.T) {
					verifySpeakerGeometry(t, sep, representation, .14+shift, .310+shift, 0, !strings.HasSuffix(representation, "separate"))
				})
			}
		}
	}
}

func TestSpeakerBoundaryUsesGlyphEdges(t *testing.T) {
	// Whole native boxes can include padding, and the terminal glyphs may
	// have different widths from the rest of each run.
	left := RecognitionText{Text: "甲乙", Box: Box{X: .2, Y: .1, Width: .065, Height: .02}, Characters: []Box{
		{X: .2, Y: .1, Width: .04, Height: .02}, {X: .24, Y: .1, Width: .02, Height: .02},
	}}
	for _, gap := range []float64{.009, .01, .011} {
		right := RecognitionText{Text: "丙丁", Box: Box{X: .26 + gap - .004, Y: .1, Width: .054, Height: .02}, Characters: []Box{
			{X: .26 + gap, Y: .1, Width: .02, Height: .02}, {X: .28 + gap, Y: .1, Width: .03, Height: .02},
		}}
		if got, want := speakerSourceSeparated(left, right, ""), gap >= .01; got != want {
			t.Errorf("gap=%v: measured separation=%t want=%t", gap, got, want)
		}
	}
}

func TestUpperBoundary(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, origin := range []float64{.10, .12, .14, .16, .18, .20, .24, .28, .32, .36, .40, .44} {
			for _, representation := range []string{"cross-separate", "same-separate", "cross-omitted", "same-omitted"} {
				t.Run(fmt.Sprintf("%s/%.2f/%s", sep, origin, representation), func(t *testing.T) {
					verifySpeakerGeometry(t, sep, representation, origin, origin+.182, 0, strings.HasSuffix(representation, "omitted"))
				})
			}
		}
	}
}

func TestPadding(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, padding := range []float64{0, .002, .004} {
			for _, representation := range []string{"cross-separate", "cross-omitted"} {
				t.Run(fmt.Sprintf("%s/padding=%.3f/%s", sep, padding, representation), func(t *testing.T) {
					verifySpeakerGeometry(t, sep, representation, .14, .32, padding, strings.HasSuffix(representation, "omitted"))
				})
			}
		}
	}
}

func TestPrintedSpace(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, rightX := range []float64{.324, .330} {
			for _, representation := range []string{"same-printed-separate", "same-printed-left-separate", "same-printed-right-separate", "same-printed-merged-ranges", "same-printed-merged-whole", "same-printed-omitted"} {
				t.Run(fmt.Sprintf("%s/%.3f/%s", sep, rightX, representation), func(t *testing.T) {
					verifySpeakerGeometry(t, sep, representation, .14, rightX, 0, !strings.HasSuffix(representation, "separate"))
				})
			}
		}
	}
}

func TestSpeakerUpperBoundaryControls(t *testing.T) {
	for _, representation := range []string{"cross-separate", "same-separate"} {
		for _, rightX := range []float64{.321, .323} {
			t.Run(fmt.Sprintf("%.3f/%s", rightX, representation), func(t *testing.T) {
				verifySpeakerGeometry(t, "～", representation, .14, rightX, 0, rightX > .322)
			})
		}
	}
	for _, representation := range []string{"cross-separate", "cross-omitted"} {
		t.Run("conservative-envelope/"+representation, func(t *testing.T) {
			verifySpeakerGeometry(t, "～", representation, .14, .326, -.004, true)
		})
	}
	for _, rightX := range []float64{.324, .330} {
		t.Run(fmt.Sprintf("%.3f/cross-printed", rightX), func(t *testing.T) {
			verifySpeakerGeometry(t, "～", "cross-printed-separate", .14, rightX, 0, true)
		})
	}
}

// Only the provider's proposed role/group changes; the PDF-native evidence stays identical.
func verifyCrossPrintedAudit(t *testing.T, sep, representation, assignment string, rightX float64, wantReview bool) {
	t.Helper()
	source, pages, results := speakerGeometryFixture(t, sep, representation, .14, rightX, 0)
	wantNames := []string{"林小明", "王子文"}
	if assignment != "complete" {
		results[2].Blocks[3].Role = "fixed_label"
		if assignment == "fixed-group" {
			results[2].Blocks[3].Group = "fixed"
		}
		wantNames = wantNames[:1]
	}
	verifySpeakerGeometryResult(t, source, pages, results, wantNames, true, wantReview)
}

func TestCrossPrintedAudit(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, x := range []float64{.320, .322, .324, .330} {
			for _, representation := range []string{"cross-printed-separate", "cross-printed-trailing-separate"} {
				for _, assignment := range []string{"complete", "fixed-role", "fixed-group"} {
					t.Run(fmt.Sprintf("%s/%.3f/%s/%s", sep, x, representation, assignment), func(t *testing.T) {
						verifyCrossPrintedAudit(t, sep, representation, assignment, x, assignment != "complete" || x > .322)
					})
				}
			}
		}
	}
}

func TestExactControl(t *testing.T) {
	for _, sep := range []string{"~", "～", "〜"} {
		for _, x := range []float64{.320, .322, .324, .330} {
			for _, assignment := range []string{"complete", "fixed-role", "fixed-group"} {
				t.Run(fmt.Sprintf("%s/%.3f/%s", sep, x, assignment), func(t *testing.T) {
					verifyCrossPrintedAudit(t, sep, "cross-printed-separate", assignment, x, assignment != "complete" || x > .322)
				})
			}
		}
	}
}

func TestCrossPrintedAuditSourceControls(t *testing.T) {
	for _, representation := range []string{"cross-printed-separate", "cross-printed-trailing-separate"} {
		for _, x := range []float64{.330, .340} {
			t.Run(fmt.Sprintf("%s/unclaimed-space/%.3f", representation, x), func(t *testing.T) {
				source, pages, results := speakerGeometryFixture(t, "～", representation, .14, x, 0)
				if representation == "cross-printed-separate" {
					results[2].Blocks[3].SourceRanges[0].Start++
				} else {
					results[2].Blocks[2].SourceRanges[0].End--
				}
				results[2].Blocks[3].Role, results[2].Blocks[3].Group = "fixed_label", "fixed"
				verifySpeakerGeometryResult(t, source, pages, results, []string{"林小明"}, true, true)
			})
		}
		for _, tc := range []struct {
			name string
			x, y float64
		}{{"far-label", .55, .08}, {"different-line-label", .330, .13}} {
			t.Run(representation+"/"+tc.name, func(t *testing.T) {
				source, _, results := speakerGeometryFixture(t, "～", representation, .14, tc.x, 0)
				page := &source.Pages[2]
				for i := range page.Texts {
					part := &page.Texts[i]
					if strings.TrimSpace(part.Text) == "王子文" {
						part.Text = strings.ReplaceAll(part.Text, "王子文", "欄目字")
						part.Box.Y = tc.y
					}
				}
				for i, point := range []rune("欄目字") {
					page.Glyphs[8+i].Text = string(point)
					page.Glyphs[8+i].Box.Y = tc.y
				}
				pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
				if err != nil {
					t.Fatal(err)
				}
				results[2].Blocks[3].Role, results[2].Blocks[3].Group = "fixed_label", "fixed"
				verifySpeakerGeometryResult(t, source, pages, results, []string{"林小明"}, true, false)
			})
		}
	}
	t.Run("no-printed-separation", func(t *testing.T) {
		verifySpeakerGeometry(t, "～", "cross-omitted", .14, .330, 0, false)
	})
}
