package onlinebulletins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// All text, identities and geometry are synthetic; check each retained run's
// destination and the deliberately omitted labels, rather than a total score.
func TestSyntheticRecognitionSourceDestinations(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	candidate, issues, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets, "v13")
	if err != nil {
		t.Fatal(err, issues)
	}
	doc := candidate.Document
	sentences := map[string]string{}
	for _, component := range doc.Components {
		for _, block := range componentBlocks(&component) {
			for _, sentence := range block.Sentences {
				sentences[sentence.ID] = sentenceIdentityText(sentence)
			}
		}
	}
	for i, result := range results {
		var expected strings.Builder
		for _, block := range result.Blocks {
			if block.Role != "fixed_label" {
				expected.WriteString(block.Text)
			}
		}
		var actual strings.Builder
		for _, slot := range doc.LayoutManifest.Pages[i].Slots {
			for _, fragment := range slot.Fragments {
				text, found := sentences[fragment.SentenceID]
				if !found {
					t.Fatal("fragment lacks a source destination", fragment)
				}
				actual.WriteString(string([]rune(text)[fragment.Start:fragment.End]))
			}
		}
		if actual.String() != expected.String() {
			t.Errorf("page %d: got %q, want %q", i+1, actual.String(), expected.String())
		}
	}
	join := func(blocks []Block) string {
		var text strings.Builder
		for _, block := range blocks {
			text.WriteString(privateBlockText(block))
		}
		return text.String()
	}
	joinItems := func(items []Item) string {
		var text strings.Builder
		for _, item := range items {
			text.WriteString(join(item.Blocks))
		}
		return text.String()
	}
	cover, body, hymn := doc.Components[0].Cover, doc.Components[1].BodySection, doc.Components[2].HymnLyrics.Hymns[0]
	for _, field := range []struct{ name, got, want string }{
		{"Welcome", join(cover.Welcome), "KEEP_welcome。"},
		{"Worship", joinItems(cover.Worship), "KEEP_song1KEEP_song2KEEP_song3"},
		{"Work", joinItems(cover.Work), "1.KEEP_work。2.KEEP_work。3.KEEP_work。"},
		{"Word", joinItems(cover.WordQuestions), "1.KEEP_question？2.KEEP_question？3.KEEP_question？4.KEEP_question？5.KEEP_question？6.KEEP_question？"},
		{"verse", join(cover.WeeklyVerses), "KEEP_verse。"},
		{"article title", privateBlockText(body.Title), "主題"},
		{"article body", join(body.Blocks), "KEEP_body。"},
		{"hymn title", privateBlockText(hymn.Title), "1.KEEP_hymn(新歌)"},
		{"hymn lyrics", join(hymn.Sections[0].Lines), "KEEP_lyric。"},
		{"back summary", joinItems(doc.Components[3].Items), "KEEP_summary。"},
		{"announcements", joinItems(doc.Components[4].Items), "1.KEEP_announcement。"},
		{"prayers", joinItems(doc.Components[5].Items), "1.KEEP_prayer。"},
	} {
		if field.got != field.want {
			t.Errorf("%s: got %q, want %q", field.name, field.got, field.want)
		}
	}
	encoded, err := json.Marshal(doc.Components)
	if err != nil || strings.Contains(string(encoded), "DROP_") || strings.Contains(string(encoded), "其他標籤") || strings.Contains(string(encoded), "Welcome：") {
		t.Fatal("excluded table content entered semantic document", err)
	}
}

func TestRecognitionRepairEchoNeedsBlindConfirmation(t *testing.T) {
	for _, finalAgrees := range []bool{false, true} {
		t.Run(map[bool]string{false: "disagrees", true: "agrees"}[finalAgrees], func(t *testing.T) {
			calls := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
					return
				}
				data, _ := json.Marshal(payload)
				if strings.Contains(string(data), "previousProposal") != (calls == 3) {
					t.Error("only the repair may see a prior proposal")
				}
				proposal := recognitionResultFixture()
				if calls == 1 || calls == 4 && !finalAgrees {
					proposal.Blocks[0].Role = "cover_welcome"
				}
				json.NewEncoder(w).Encode(recognitionResponse(proposal))
			}))
			defer server.Close()
			client, err := NewAzureExtractor(server.URL, "candidate", "key", "", server.Client())
			if err != nil {
				t.Fatal(err)
			}
			var phases, errorCodes []string
			result, usage, err := client.RecognizeVerifiedPage(t.Context(), recognitionFixture(t), func(phase string, _ RecognitionResult, _, _ RecognitionUsage, code string) error {
				phases = append(phases, phase)
				errorCodes = append(errorCodes, code)
				return nil
			})
			if calls != 4 || usage.Requests != 4 || (err == nil) != finalAgrees || (result.SemanticSHA256 != "") != finalAgrees {
				t.Fatalf("calls=%d requests=%d receipt=%t phases=%v err=%v", calls, usage.Requests, result.SemanticSHA256 != "", phases, err)
			}
			if slices.Contains(phases[:3], "verified") || (phases[3] == "verified") != finalAgrees || errorCodes[2] != "" {
				t.Fatal("an anchored response was treated as independent", phases)
			}
		})
	}
}

func TestRecognitionRepairCancellationKeepsFailureClass(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls == 3 {
			cancel()
			return
		}
		proposal := recognitionResultFixture()
		proposal.Blocks[0].SourceIDs = proposal.Blocks[0].SourceIDs[:1]
		json.NewEncoder(w).Encode(recognitionResponse(proposal))
	}))
	defer server.Close()
	client, err := NewAzureExtractor(server.URL, "candidate", "key", "", server.Client())
	if err != nil {
		t.Fatal(err)
	}
	result, _, err := client.RecognizeVerifiedPage(ctx, recognitionFixture(t), nil)
	if calls != 3 || !errors.Is(err, context.Canceled) || result.SemanticSHA256 != "" {
		t.Fatalf("cancellation became a recognition failure: calls=%d err=%v", calls, err)
	}
}

func syntheticSplitTitle(t *testing.T, prefixRole string, framed bool) (DocumentCandidate, []ReviewIssue, error) {
	t.Helper()
	return syntheticSplitTitleWithGeometry(t, prefixRole, framed, true, "～")
}

func syntheticSplitTitleWithGeometry(t *testing.T, prefixRole string, framed, nextFramed bool, separator string, prose ...string) (DocumentCandidate, []ReviewIssue, error) {
	t.Helper()
	source, pages, results := splitTitleFixture(t, prefixRole, framed, nextFramed, separator, false, .14, prose...)
	return assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
}

func splitTitleFixture(t *testing.T, prefixRole string, framed, nextFramed bool, separator string, segmented bool, prefixX float64, prose ...string) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	source, _, original := recognitionDocumentFixture(t)
	prefix := GeometryText{Text: "美", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: prefixX, Y: .89, Width: .02, Height: .02}}
	source.Pages[1].Texts = append(source.Pages[1].Texts, prefix)
	if framed {
		source.Pages[1].Frames = append(source.Pages[1].Frames, GeometryFrame{Element: "bodyHeadingFrame", Box: prefix.Box})
	}
	heading := "好的明天" + separator + "甲"
	headingBox := Box{X: .14, Y: .08, Width: .12, Height: .02}
	newPage := GeometryPage{Number: 3, Width: source.Pages[1].Width, Height: source.Pages[1].Height, Texts: []GeometryText{
		{Text: heading, FontFamily: "MingLiU", FontSize: 12, Box: headingBox},
		{Text: "看見美好的明天。", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .14, Y: .2, Width: .5, Height: .02}},
	}, Frames: []GeometryFrame{{Element: "bodyHeadingFrame", Box: Box{X: .14, Y: .08, Width: .08, Height: .02}}}}
	if len(prose) > 0 {
		newPage.Texts = newPage.Texts[:1]
		for i, line := range prose {
			newPage.Texts = append(newPage.Texts, GeometryText{Text: line, FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .14, Y: .2 + .03*float64(i), Width: .5, Height: .02}})
		}
	}
	if !nextFramed {
		newPage.Frames = nil
	}
	if segmented {
		runs := []GeometryText{
			{Text: "好的明天", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .14, Y: .08, Width: .08, Height: .02}},
			{Text: separator, FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .22, Y: .08, Width: .02, Height: .02}},
			{Text: "甲", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .24, Y: .08, Width: .02, Height: .02}},
		}
		newPage.Texts = append(runs, newPage.Texts[1:]...)
	}
	for i, ch := range []rune(heading) {
		newPage.Glyphs = append(newPage.Glyphs, GeometryGlyph{Text: string(ch), Box: Box{X: .14 + .02*float64(i), Y: .08, Width: .02, Height: .02}})
	}
	source.Pages = slices.Insert(source.Pages, 2, newPage)
	for i := range source.Pages {
		source.Pages[i].Number = i + 1
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	var results []RecognitionResult
	for i, page := range pages {
		result := RecognitionResult{Page: page.Page, Blocks: []RecognitionBlock{}, UnassignedIDs: []string{}}
		for _, part := range page.Native {
			if i == 2 {
				if segmented && part.Box.Y < .1 {
					role := "body_title"
					switch part.Text {
					case separator:
						role = "body_separator"
					case "甲":
						role = "body_speaker"
					}
					block := RecognitionBlock{Mode: "native", Role: role, Group: "new-article", SourceIDs: []string{part.ID}, Text: part.Text, Box: part.Box}
					if role == "body_title" {
						block.SectionKind = "reflection"
					}
					result.Blocks = append(result.Blocks, block)
				} else if part.Text == heading {
					for j, role := range []string{"body_title", "body_separator", "body_speaker"} {
						bounds := []int{0, 4, 5, 6}
						block := RecognitionBlock{Mode: "native", Role: role, Group: "new-article", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: part.ID, Start: bounds[j], End: bounds[j+1]}}}
						if j == 0 {
							block.SectionKind = "reflection"
						}
						block.Text, block.Box, _ = recognitionNativeValue(page, block)
						result.Blocks = append(result.Blocks, block)
					}
				} else {
					result.Blocks = append(result.Blocks, RecognitionBlock{Mode: "native", Role: "body_paragraph", Group: "new-article", SourceIDs: []string{part.ID}, Text: part.Text, Box: part.Box})
				}
				continue
			}
			oldPage := i
			if i > 2 {
				oldPage--
			}
			block := RecognitionBlock{Mode: "native", Role: "fixed_label", Group: "fixed", SourceIDs: []string{part.ID}, Text: part.Text, Box: part.Box}
			for _, old := range original[oldPage].Blocks {
				if old.Text == part.Text {
					block.Role, block.Group, block.SectionKind = old.Role, old.Group, old.SectionKind
					break
				}
			}
			if i == 1 && part.Text == prefix.Text {
				block.Role = prefixRole
			}
			result.Blocks = append(result.Blocks, block)
		}
		results = append(results, result)
	}
	return source, pages, results
}

func TestSyntheticSplitTitleSurvivesAssemblyAndFontGate(t *testing.T) {
	candidate, issues, err := syntheticSplitTitle(t, "fixed_label", true)
	if err != nil {
		t.Fatal(err, issues)
	}
	doc := candidate.Document
	title := doc.Components[2].BodySection.Title
	if privateBlockText(title) != "美好的明天" || title.Sentences[0].Source.Page != 2 {
		t.Fatal("cross-page title or source origin lost", title)
	}
	lastPrevious := doc.LayoutManifest.Pages[1].Slots[len(doc.LayoutManifest.Pages[1].Slots)-1]
	firstNext := doc.LayoutManifest.Pages[2].Slots[0]
	if lastPrevious.BlockID != title.ID || lastPrevious.Box != (Box{X: .14, Y: .89, Width: .02, Height: .02}) || lastPrevious.Fragments[0].End != 1 || firstNext.ContinuationOf != lastPrevious.ID || firstNext.Fragments[0].Start != 1 || firstNext.Fragments[0].End != 5 {
		t.Fatal("source page and fragment boundaries lost", lastPrevious, firstNext)
	}
	// Native font coverage must inspect the recovered character before layout.
	coverage := FontCoverage{"body": {{0, '美' - 1}, {'美' + 1, 0x10ffff}}}
	found := false
	for _, issue := range coverage.apply(doc) {
		if issue.BlockID == title.ID && issue.Code == "unknown_font_role" && issue.Blocking {
			found = true
		}
	}
	if !found {
		t.Fatal("restored glyph bypassed font coverage")
	}
	if _, err = ValidateDocument(*doc); err != nil {
		t.Fatal(err)
	}
}

func TestRecognitionSplitTitleRejectsCreditAndUnknownOrigin(t *testing.T) {
	for _, tc := range []struct {
		role             string
		framed, blocking bool
	}{
		{"body_editor", true, false}, {"body_transcriber", true, false}, {"body_date", true, false}, {"fixed_label", false, true},
	} {
		t.Run(tc.role, func(t *testing.T) {
			candidate, issues, err := syntheticSplitTitle(t, tc.role, tc.framed)
			if err != nil {
				t.Fatal(err)
			}
			title := candidate.Document.Components[2].BodySection.Title
			if privateBlockText(title) != "好的明天" || title.Sentences[0].Source.Page != 3 {
				t.Errorf("omitted source was joined to title: %q", privateBlockText(title))
			}
			found := false
			for _, issue := range issues {
				if issue.BlockID == title.ID && issue.Blocking {
					found = true
				}
			}
			if tc.blocking && !found {
				t.Error("unknown split title origin did not block review")
			}
		})
	}
}

func TestRecognitionSplitTitleEditPreservesBothFrames(t *testing.T) {
	candidate, _, err := syntheticSplitTitle(t, "fixed_label", true)
	if err != nil {
		t.Fatal(err)
	}
	doc := *candidate.Document
	var components []Component
	if err = json.Unmarshal(comparisonJSON(doc.Components), &components); err != nil {
		t.Fatal(err)
	}
	for i := range components {
		for _, block := range componentBlocks(&components[i]) {
			for j := range block.Sentences {
				block.Sentences[j].Source = nil
			}
		}
	}
	title := &components[2].BodySection.Title
	title.Sentences[0].Spans[0].Text = "美好的明日"
	draft, err := EditComponents(doc, components)
	if err != nil {
		t.Fatal(err)
	}
	prefix, suffix := draft.LayoutManifest.Pages[1].Slots[len(draft.LayoutManifest.Pages[1].Slots)-1], draft.LayoutManifest.Pages[2].Slots[0]
	originalPrefix, originalSuffix := doc.LayoutManifest.Pages[1].Slots[len(doc.LayoutManifest.Pages[1].Slots)-1], doc.LayoutManifest.Pages[2].Slots[0]
	if prefix.ID != originalPrefix.ID || suffix.ID != originalSuffix.ID || prefix.Box != originalPrefix.Box || suffix.Box != originalSuffix.Box || !prefix.SourceLine || !suffix.SourceLine || prefix.BlockID != title.ID || suffix.BlockID != title.ID || prefix.Fragments[0].End != 1 || suffix.Fragments[0].Start != 1 || suffix.Fragments[0].End != 5 || suffix.ContinuationOf != prefix.ID {
		t.Fatal("edit lost source continuation", prefix, suffix)
	}
}

func TestRecognitionLaterCancellationRecordsTimeout(t *testing.T) {
	for _, at := range []int{3, 4} {
		t.Run(map[int]string{3: "repair", 4: "blind"}[at], func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				calls++
				if calls == at {
					cancel()
					return
				}
				proposal := recognitionResultFixture()
				if calls <= 2 {
					proposal.Blocks[0].SourceIDs = proposal.Blocks[0].SourceIDs[:1]
				}
				json.NewEncoder(w).Encode(recognitionResponse(proposal))
			}))
			defer server.Close()
			client, err := NewAzureExtractor(server.URL, "candidate", "key", "", server.Client())
			if err != nil {
				t.Fatal(err)
			}
			var code, phase string
			_, usage, err := client.RecognizeVerifiedPage(ctx, recognitionFixture(t), func(p string, _ RecognitionResult, _, _ RecognitionUsage, c string) error {
				phase, code = p, c
				return nil
			})
			if !errors.Is(err, context.Canceled) || code != "extraction_timeout" || phase != "verification" || usage.Requests != at {
				t.Fatalf("calls=%d requests=%d phase=%s code=%s err=%v", calls, usage.Requests, phase, code, err)
			}
		})
	}
}

func TestRecognitionCachedCandidateCannotAddGlyphAfterFontCoverage(t *testing.T) {
	candidate, _, err := syntheticSplitTitle(t, "fixed_label", true)
	if err != nil {
		t.Fatal(err)
	}
	doc := candidate.Document
	title := &doc.Components[2].BodySection.Title
	prefixPage := &doc.LayoutManifest.Pages[1]
	suffix := &doc.LayoutManifest.Pages[2].Slots[0]
	prefixPage.Slots = prefixPage.Slots[:len(prefixPage.Slots)-1]
	suffix.ContinuationOf = ""
	suffix.Fragments[0].Start, suffix.Fragments[0].End = 0, 4
	title.Sentences[0].Spans = []Span{{Text: "好的明天", FontRole: "scripture"}}
	title.Sentences[0].Source = &SourceLocation{Page: 3, StartsPDFPage: true, Box: Box{X: .14, Y: .08, Width: .08, Height: .02}}
	coverage := FontCoverage{"scripture": {{0, '美' - 1}, {'美' + 1, 0x10ffff}}}
	issues := coverage.apply(doc)
	candidate.Recognition = &RecognitionEvidence{ProtocolSHA256: RecognitionProtocolSHA256(), Deployment: RecognitionDeployment, ModelVersion: RecognitionModelVersion, SourceSHA256: doc.SourceAssetChecksum}
	for i := 1; i <= doc.SourcePageCount; i++ {
		candidate.Recognition.Pages = append(candidate.Recognition.Pages, RecognitionPageEvidence{Page: i, InputSHA256: strings.Repeat("a", 64), SemanticSHA256: strings.Repeat("b", 64), Usage: RecognitionUsage{Model: RecognitionModelName, Requests: 2}})
	}
	worker := ExtractionWorker{Recognize: func(context.Context, ExtractionJob) (DocumentCandidate, []ReviewIssue, error) {
		return candidate, issues, nil
	}}
	got, findings, err := worker.process(t.Context(), ExtractionJob{TemplateVersion: "v1", ExtractorVersion: RecognitionExtractorVersion(), SourceAssetChecksum: doc.SourceAssetChecksum, Canonical: candidateIssue()})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(privateBlockText(got.Document.Components[2].BodySection.Title), "美") {
		for _, issue := range findings {
			if issue.BlockID == title.ID && issue.Code == "unknown_font_role" && issue.Blocking {
				return
			}
		}
		t.Fatal("snapshot gained a glyph after font validation")
	}
}

func TestRecognitionSplitTitleOmittedOwnershipRequiresBlindAgreement(t *testing.T) {
	input := recognitionFixture(t)
	input.Page, input.TotalPages = 2, 5
	input.Native = []RecognitionText{{ID: "p2-t1", Text: "美", Box: Box{X: .14, Y: .89, Width: .02, Height: .02}}}
	result := RecognitionResult{Page: 2, Blocks: []RecognitionBlock{{Role: "fixed_label", Mode: "native", Group: "fixed", SourceIDs: []string{"p2-t1"}}}, UnassignedIDs: []string{}}
	first, ok := recognitionSemanticSHA256(input, result)
	if !ok {
		t.Fatal("invalid fixture")
	}
	for _, role := range []string{"body_editor", "body_transcriber", "body_date"} {
		result.Blocks[0].Role = role
		second, valid := recognitionSemanticSHA256(input, result)
		if !valid || second == first {
			t.Fatal("omitted credit role mistaken for a title candidate", role)
		}
	}
}

func TestRecognitionWorkerRechecksCachedTitleFont(t *testing.T) {
	candidate, _, err := syntheticSplitTitle(t, "fixed_label", true)
	if err != nil {
		t.Fatal(err)
	}
	doc := candidate.Document
	title := &doc.Components[2].BodySection.Title
	title.Sentences[0].Spans = []Span{{Text: "美好的明天", FontRole: "scripture"}}
	candidate.Recognition = &RecognitionEvidence{ProtocolSHA256: RecognitionProtocolSHA256(), Deployment: RecognitionDeployment, ModelVersion: RecognitionModelVersion, SourceSHA256: doc.SourceAssetChecksum}
	for i := 1; i <= doc.SourcePageCount; i++ {
		candidate.Recognition.Pages = append(candidate.Recognition.Pages, RecognitionPageEvidence{Page: i, InputSHA256: strings.Repeat("a", 64), SemanticSHA256: strings.Repeat("b", 64), Usage: RecognitionUsage{Model: RecognitionModelName, Requests: 2}})
	}
	coverage := FontCoverage{"body": {{0, 0x10ffff}}, "scripture": {{0, '美' - 1}, {'美' + 1, 0x10ffff}}}
	worker := ExtractionWorker{FontCoverage: coverage, Recognize: func(context.Context, ExtractionJob) (DocumentCandidate, []ReviewIssue, error) {
		return candidate, nil, nil
	}}
	job := ExtractionJob{TemplateVersion: "v1", ExtractorVersion: RecognitionExtractorVersion(), SourceAssetChecksum: doc.SourceAssetChecksum, Canonical: candidateIssue()}
	_, issues, err := worker.process(t.Context(), job)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, issue := range issues {
		if issue.BlockID == title.ID && issue.Code == "unknown_font_role" && issue.Blocking {
			found = true
		}
	}
	if !found {
		t.Fatal("cached V13 title bypassed actual Kai face coverage")
	}
	candidate.Recognition.ProtocolSHA256 = obsoleteRecognitionProtocol
	if _, _, err = worker.process(t.Context(), job); !errors.Is(err, ErrRecognition) {
		t.Fatal("obsolete snapshot was not fenced", err)
	}
}

func TestRecognitionSplitTitleAlternateSeparatorsAndMissingFrame(t *testing.T) {
	for _, tc := range []struct {
		separator string
		nextFrame bool
	}{{"~", true}, {"〜", true}, {"～", false}} {
		for _, previousFrame := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/previous=%t/next=%t", tc.separator, previousFrame, tc.nextFrame), func(t *testing.T) {
				candidate, issues, err := syntheticSplitTitleWithGeometry(t, "fixed_label", previousFrame, tc.nextFrame, tc.separator)
				if err != nil {
					t.Fatal(err)
				}
				title := candidate.Document.Components[2].BodySection.Title
				blocked := false
				for _, issue := range issues {
					if issue.BlockID == title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking {
						blocked = true
					}
				}
				if previousFrame && tc.nextFrame {
					if privateBlockText(title) != "美好的明天" {
						t.Errorf("supported title missing prefix: %q", privateBlockText(title))
					}
				} else if privateBlockText(title) != "好的明天" || !blocked {
					t.Errorf("uncertain title silently lost glyph: %q blocked=%t", privateBlockText(title), blocked)
				}
			})
		}
	}
}

func TestRecognitionSplitTitleWithoutExactProseRepeat(t *testing.T) {
	for _, prose := range [][]string{{"美好", "的明天。"}, {"今天有盼望。"}} {
		for _, priorFrame := range []bool{false, true} {
			for _, nextFrame := range []bool{false, true} {
				candidate, issues, err := syntheticSplitTitleWithGeometry(t, "fixed_label", priorFrame, nextFrame, "～", prose...)
				if err != nil {
					t.Fatal(err)
				}
				title := candidate.Document.Components[2].BodySection.Title
				blocked := slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
					return issue.BlockID == title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
				})
				if privateBlockText(title) != "好的明天" || !blocked {
					t.Errorf("prose %v frames=%t/%t: ambiguous title %q issues=%v", prose, priorFrame, nextFrame, privateBlockText(title), issues)
				}
			}
		}
	}
}

func splitTitleFooterFixture(t *testing.T, role, variant string, segmented, prior, next bool, separator string, x float64, prose ...string) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	source, pages, results := splitTitleFixture(t, role, prior, next, separator, segmented, x, prose...)
	switch variant {
	case "page-number", "numeric-small-ascii", "numeric-small-fullwidth", "numeric-small-circle", "numeric-small-same-value":
		if variant != "page-number" {
			prefix := map[string]string{"numeric-small-ascii": "3", "numeric-small-fullwidth": "４", "numeric-small-circle": "⑤", "numeric-small-same-value": "2"}[variant]
			for i := range source.Pages[1].Texts {
				if source.Pages[1].Texts[i].Text == "美" {
					source.Pages[1].Texts[i].Text = prefix
				}
			}
			for i := range pages[1].Native {
				if pages[1].Native[i].Text == "美" {
					pages[1].Native[i].Text = prefix
					pages[1].Native[i].Characters = nil
				}
			}
			for i := range source.Pages[2].Texts {
				source.Pages[2].Texts[i].Text = strings.ReplaceAll(source.Pages[2].Texts[i].Text, "好的明天", "個新開始")
			}
			for i := range pages[2].Native {
				pages[2].Native[i].Text = strings.ReplaceAll(pages[2].Native[i].Text, "好的明天", "個新開始")
				pages[2].Native[i].Characters = nil
			}
			for i := range source.Pages[2].Glyphs {
				glyph := &source.Pages[2].Glyphs[i]
				for j, before := range []rune("好的明天") {
					if glyph.Text == string(before) {
						glyph.Text = string([]rune("個新開始")[j])
					}
				}
			}
		}
		footer := GeometryText{Text: "2", FontFamily: "MingLiU", FontSize: 10, Box: Box{X: .47, Y: .95, Width: .02, Height: .02}}
		source.Pages[1].Texts = append(source.Pages[1].Texts, footer)
		part := RecognitionText{ID: fmt.Sprintf("p2-t%d", len(pages[1].Native)+1), Text: footer.Text, Box: footer.Box}
		pages[1].Native = append(pages[1].Native, part)
		results[1].Blocks = append(results[1].Blocks, RecognitionBlock{Mode: "native", Role: "fixed_label", Group: "fixed", Text: part.Text, Box: part.Box, SourceIDs: []string{part.ID}})
	case "separate-han", "separate-mixed", "separate-credit", "separate-number":
		prefix := map[string]string{"separate-han": "美", "separate-mixed": "更美、更", "separate-credit": "美", "separate-number": "2"}[variant]
		page := &source.Pages[1]
		page.Texts = append(page.Texts, GeometryText{Text: "甲", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .10, Y: .89, Width: .02, Height: .02}})
		for i := range page.Texts {
			if page.Texts[i].Text == "美" {
				page.Texts[i].Text = prefix
			}
		}
		j := slices.IndexFunc(pages[1].Native, func(part RecognitionText) bool { return part.Text == "美" })
		prior := pages[1].Native[j]
		part := RecognitionText{ID: prior.ID, Text: "甲", Box: Box{X: .10, Y: .89, Width: .02, Height: .02}}
		prior.ID = fmt.Sprintf("p2-t%d", j+2)
		prior.Text = prefix
		prior.Characters = nil
		pages[1].Native = slices.Replace(pages[1].Native, j, j+1, part, prior)
		for i, block := range results[1].Blocks {
			if block.Text != "美" {
				continue
			}
			block.Text = prefix
			block.SourceIDs = []string{prior.ID}
			results[1].Blocks = slices.Replace(results[1].Blocks, i, i+1, RecognitionBlock{Mode: "native", Role: "body_paragraph", Group: "article", Text: part.Text, Box: part.Box, SourceIDs: []string{part.ID}}, block)
			break
		}
	case "mixed-punct", "mixed-digits", "mixed-split", "page-number-only", "numeric-colon", "numeric-scripture", "numeric-symbol", "numeric-year":
		prefix := map[string]string{"mixed-punct": "更美、更", "mixed-digits": "迎向2027更", "mixed-split": "更美", "page-number-only": "2", "numeric-colon": "2027：", "numeric-scripture": "3:16—", "numeric-symbol": "—", "numeric-year": "2027"}[variant]
		for i := range source.Pages[1].Texts {
			if source.Pages[1].Texts[i].Text == "美" {
				source.Pages[1].Texts[i].Text = prefix
			}
		}
		for i := range pages[1].Native {
			if pages[1].Native[i].Text == "美" {
				pages[1].Native[i].Text = prefix
				pages[1].Native[i].Characters = nil
			}
		}
		for i := range results[1].Blocks {
			if results[1].Blocks[i].Text == "美" {
				results[1].Blocks[i].Text = prefix
			}
		}
		if variant == "page-number-only" {
			// A genuine physical page number is a separate footer, not a
			// title-shaped source inside a measured heading frame.
			for i := range source.Pages[1].Texts {
				if source.Pages[1].Texts[i].Text == "2" {
					source.Pages[1].Texts[i].Box = Box{X: .47, Y: .95, Width: .02, Height: .02}
					source.Pages[1].Texts[i].FontSize = 10
				}
			}
			for i := range pages[1].Native {
				if pages[1].Native[i].Text == "2" {
					pages[1].Native[i].Box = Box{X: .47, Y: .95, Width: .02, Height: .02}
				}
			}
			source.Pages[1].Frames = slices.DeleteFunc(source.Pages[1].Frames, func(f GeometryFrame) bool {
				return f.Element == "bodyHeadingFrame" && f.Box.Y == .89
			})
		}
		if variant == "mixed-split" {
			part := GeometryText{Text: "、更", FontFamily: "MingLiU", FontSize: 12, Box: Box{X: .16, Y: .89, Width: .02, Height: .02}}
			source.Pages[1].Texts = append(source.Pages[1].Texts, part)
			native := RecognitionText{ID: fmt.Sprintf("p2-t%d", len(pages[1].Native)+1), Text: part.Text, Box: part.Box}
			pages[1].Native = append(pages[1].Native, native)
			results[1].Blocks = append(results[1].Blocks, RecognitionBlock{Mode: "native", Role: role, Group: "fixed", Text: native.Text, Box: native.Box, SourceIDs: []string{native.ID}})
		}
	case "prefix-boundary":
		for i := range source.Pages[1].Texts {
			if source.Pages[1].Texts[i].Text == "美" {
				source.Pages[1].Texts[i].Box.Y = .799
			}
		}
		for i := range source.Pages[1].Frames {
			if source.Pages[1].Frames[i].Element == "bodyHeadingFrame" && source.Pages[1].Frames[i].Box.Y == .89 {
				source.Pages[1].Frames[i].Box.Y = .799
			}
		}
		for i := range pages[1].Native {
			if pages[1].Native[i].Text == "美" {
				pages[1].Native[i].Box.Y = .799
				pages[1].Native[i].Characters = nil
			}
		}
	case "heading-boundary":
		for i := range source.Pages[2].Texts {
			if source.Pages[2].Texts[i].Box.Y == .08 {
				source.Pages[2].Texts[i].Box.Y = .151
			}
		}
		for i := range source.Pages[2].Glyphs {
			if source.Pages[2].Glyphs[i].Box.Y == .08 {
				source.Pages[2].Glyphs[i].Box.Y = .151
			}
		}
		for i := range source.Pages[2].Frames {
			if source.Pages[2].Frames[i].Box.Y == .08 {
				source.Pages[2].Frames[i].Box.Y = .151
			}
		}
		for i := range pages[2].Native {
			if pages[2].Native[i].Box.Y == .08 {
				pages[2].Native[i].Box.Y = .151
				pages[2].Native[i].Characters = nil
			}
		}
	case "two-glyph":
		for i := range source.Pages[1].Texts {
			if source.Pages[1].Texts[i].Text == "美" {
				source.Pages[1].Texts[i].Text = "真美"
			}
		}
		for i := range pages[1].Native {
			if pages[1].Native[i].Text == "美" {
				pages[1].Native[i].Text = "真美"
				pages[1].Native[i].Characters = nil
			}
		}
		for i := range results[1].Blocks {
			if results[1].Blocks[i].Text == "美" {
				results[1].Blocks[i].Text = "真美"
			}
		}
	case "separator-gap":
		for i := range source.Pages[2].Glyphs {
			if source.Pages[2].Glyphs[i].Text == separator || source.Pages[2].Glyphs[i].Text == "甲" {
				source.Pages[2].Glyphs[i].Box.X += .021
			}
		}
		for i := range source.Pages[2].Texts {
			if source.Pages[2].Texts[i].Text == separator || source.Pages[2].Texts[i].Text == "甲" {
				source.Pages[2].Texts[i].Box.X += .021
			}
		}
		for i := range pages[2].Native {
			if pages[2].Native[i].Text == separator || pages[2].Native[i].Text == "甲" {
				pages[2].Native[i].Box.X += .021
				pages[2].Native[i].Characters = nil
			}
		}
		for i := range results[2].Blocks {
			if results[2].Blocks[i].Text == separator || results[2].Blocks[i].Text == "甲" {
				results[2].Blocks[i].Box.X += .021
			}
		}
	}
	// Rebuild the real native catalog from the changed geometry and
	// independently materialize each source reference used by the fixture.
	prepared, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	for i := range prepared {
		if len(prepared[i].Native) != len(pages[i].Native) {
			t.Fatalf("native catalog differs on page %d", i+1)
		}
		for j, native := range prepared[i].Native {
			if want := pages[i].Native[j]; native.ID != want.ID || native.Text != want.Text || native.Box != want.Box {
				t.Fatalf("native source identity changed: %v vs %v", native, want)
			}
		}
		for j := range results[i].Blocks {
			block := &results[i].Blocks[j]
			if block.Mode == "native" {
				var ok bool
				block.Text, block.Box, ok = recognitionNativeValue(prepared[i], *block)
				if !ok {
					t.Fatalf("fixture cannot materialize %v", *block)
				}
			}
		}
	}
	return source, prepared, results
}

func TestRecognitionRunnerSplitNativeTitleNeedsReview(t *testing.T) {
	for _, tc := range []struct {
		name, role, variant    string
		segmented, prior, next bool
		x                      float64
		prose                  []string
		blocked                bool
	}{
		{"split-lines", "fixed_label", "", true, false, false, .14, []string{"美好", "的明天。"}, true},
		{"no-repeat", "fixed_label", "", true, false, false, .14, []string{"今天有盼望。"}, true},
		{"shifted-frames", "fixed_label", "", false, true, true, .143, []string{"看見美好的明天。"}, true},
		{"credit", "body_editor", "", true, false, false, .14, []string{"美好", "的明天。"}, false},
		{"footer-page-number", "fixed_label", "page-number", false, true, true, .14, []string{"看見美好的明天。"}, true},
		{"two-glyph", "fixed_label", "two-glyph", false, true, true, .14, []string{"看見美好的明天。"}, true},
		{"offset-glyph", "fixed_label", "", false, true, true, .161, []string{"看見美好的明天。"}, true},
		{"separator-gap", "fixed_label", "separator-gap", true, false, false, .14, []string{"今天有盼望。"}, true},
		{"credit-footer", "body_editor", "page-number", false, true, true, .14, []string{"看見美好的明天。"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, pages, results := splitTitleFooterFixture(t, tc.role, tc.variant, tc.segmented, tc.prior, tc.next, "～", tc.x, tc.prose...)
			snapshot := ConversionTemplateSettings()
			job := ExtractionJob{Canonical: candidateIssue(), SourceAssetChecksum: source.SourceSHA256, TemplateSnapshot: &snapshot, ExtractorVersion: RecognitionExtractorVersion(), LeaseUntil: time.Now().Add(RecognitionJobTimeout)}
			store := &recognitionMemoryStore{pages: map[int]RecognitionCheckpoint{}}
			var continuation *RecognitionContinuation
			for i, input := range pages {
				input.Canonical, input.Continuation = &job.Canonical.Metadata, continuation
				result := results[i]
				var ok bool
				result.SemanticSHA256, ok = recognitionSemanticSHA256(input, result)
				if !ok || !validMaterializedRecognition(input, result) {
					t.Fatalf("invalid page %d", input.Page)
				}
				raw, _ := json.Marshal(input)
				hash := sha256.Sum256(raw)
				store.pages[input.Page] = RecognitionCheckpoint{Canonical: job.Canonical.Metadata, Page: input.Page, Phase: "verified", InputSHA256: hex.EncodeToString(hash[:]), ProtocolSHA256: RecognitionProtocolSHA256(), Deployment: RecognitionDeployment, ModelVersion: RecognitionModelVersion, Result: result, TotalUsage: RecognitionUsage{Model: RecognitionDeployment, Requests: 2}}
				var err error
				continuation, err = NextRecognitionContinuation(input, result)
				if err != nil {
					t.Fatal(err)
				}
			}
			runner := RecognitionRunner{Client: &AzureExtractor{deployment: RecognitionDeployment}, Store: store, Assets: validDocument(5).LayoutManifest.Assets, RendererVersion: "v13"}
			candidate, issues, err := runner.Run(t.Context(), job, source, pages, nil)
			if err != nil {
				t.Fatal(err)
			}
			title := candidate.Document.Components[2].BodySection.Title
			blocked := slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
				return issue.Code == "ambiguous_body_heading" && issue.BlockID == title.ID && issue.Blocking
			})
			if privateBlockText(title) != "好的明天" || blocked != tc.blocked || store.attempts != 0 {
				t.Fatalf("title=%q blocked=%v issues=%v requests=%d", privateBlockText(title), blocked, issues, store.attempts)
			}
		})
	}
}

func TestRecognitionFooterRoleBindsSourceID(t *testing.T) {
	for _, variant := range []string{"page-number", "two-glyph"} {
		t.Run(variant, func(t *testing.T) {
			_, pages, results := splitTitleFooterFixture(t, "fixed_label", variant, false, true, true, "～", .14)
			input, result := pages[1], results[1]
			first, ok := recognitionSemanticSHA256(input, result)
			if !ok {
				t.Fatal("invalid fixture")
			}
			for i := range result.Blocks {
				if result.Blocks[i].Text == "美" || result.Blocks[i].Text == "真美" {
					result.Blocks[i].Role = "body_editor"
				}
			}
			second, ok := recognitionSemanticSHA256(input, result)
			if !ok || first == second {
				t.Fatal("footer source ownership independently disagreed but receipt matched")
			}
		})
	}
}

func TestRecognitionFooterCandidatesAcrossGeometry(t *testing.T) {
	for _, variant := range []string{"page-number", "two-glyph", "offset-glyph", "separator-gap"} {
		for _, separator := range []string{"~", "～", "〜"} {
			for _, prior := range []bool{false, true} {
				for _, next := range []bool{false, true} {
					for _, segmented := range []bool{false, true} {
						if variant == "separator-gap" && (!segmented || prior || next) {
							continue
						}
						t.Run(fmt.Sprintf("%s/%s/%t/%t/%t", variant, separator, prior, next, segmented), func(t *testing.T) {
							x := .14
							if variant == "offset-glyph" {
								x = .161
							}
							source, pages, results := splitTitleFooterFixture(t, "fixed_label", variant, segmented, prior, next, separator, x, "美好", "的明天。")
							candidate, issues, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
							if err != nil {
								t.Fatal(err)
							}
							title := candidate.Document.Components[2].BodySection.Title
							if privateBlockText(title) != "好的明天" || !slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
								return issue.BlockID == title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
							}) {
								t.Fatal("weak evidence silently lost or guessed title", privateBlockText(title), issues)
							}
						})
					}
				}
			}
		}
	}
}

func TestRecognitionFooterOwnershipThroughBlindRunner(t *testing.T) {
	for _, tc := range []struct {
		name, variant, prefix, role          string
		segmented, disagree, repair, blocked bool
	}{
		{"page-number-agree", "page-number", "美", "fixed_label", false, false, false, true},
		{"page-number-disagree", "page-number", "美", "fixed_label", false, true, false, true},
		{"mixed-punctuation-disagree", "mixed-punct", "更美、更", "fixed_label", false, true, false, true},
		{"mixed-digits-disagree", "mixed-digits", "迎向2027更", "fixed_label", false, true, false, true},
		{"prefix-boundary-disagree", "prefix-boundary", "美", "fixed_label", false, true, false, true},
		{"mixed-punctuation-agree", "mixed-punct", "更美、更", "fixed_label", false, false, false, true},
		{"mixed-punctuation-resolved", "mixed-punct", "更美、更", "fixed_label", false, false, true, true},
		{"heading-boundary-four-reads", "heading-boundary", "美", "fixed_label", false, false, true, true},
		{"mixed-digits-agree", "mixed-digits", "迎向2027更", "fixed_label", true, false, false, true},
		{"prefix-boundary-agree", "prefix-boundary", "美", "fixed_label", true, false, false, true},
		{"split-prefix-agree", "mixed-split", "更美、更", "fixed_label", true, false, false, true},
		{"split-prefix-disagree", "mixed-split", "更美、更", "fixed_label", true, true, false, true},
		{"genuine-credit", "mixed-punct", "更美、更", "body_editor", false, false, false, false},
		{"pure-page-number", "page-number-only", "2", "fixed_label", false, false, false, false},
		{"different-id-column-han", "separate-han", "美", "fixed_label", false, false, false, true},
		{"different-id-column-mixed", "separate-mixed", "更美、更", "fixed_label", false, false, false, true},
		{"numeric-colon", "numeric-colon", "2027：", "fixed_label", false, false, false, true},
		{"numeric-scripture", "numeric-scripture", "3:16—", "fixed_label", false, false, false, true},
		{"numeric-year-strong-evidence", "numeric-year", "2027", "fixed_label", false, false, false, true},
		{"different-id-column-repaired", "separate-han", "美", "fixed_label", false, false, true, true},
		{"numeric-colon-repaired", "numeric-colon", "2027：", "fixed_label", false, false, true, true},
		{"different-id-credit", "separate-credit", "美", "body_editor", false, false, false, false},
		{"different-id-number-title", "separate-number", "2", "fixed_label", false, false, false, true},
		{"numeric-small-ascii", "numeric-small-ascii", "3", "fixed_label", false, false, false, true},
		{"numeric-small-fullwidth", "numeric-small-fullwidth", "４", "fixed_label", false, false, false, true},
		{"numeric-small-circle", "numeric-small-circle", "⑤", "fixed_label", false, false, false, true},
		{"numeric-small-repaired", "numeric-small-ascii", "3", "fixed_label", false, false, true, true},
		{"numeric-small-same-value", "numeric-small-same-value", "2", "fixed_label", false, false, false, true},
		{"numeric-small-same-value-separated", "numeric-small-same-value", "2", "fixed_label", true, false, true, true},
		{"punctuation-only-strong-evidence", "numeric-symbol", "—", "fixed_label", true, false, false, true},
		{"numeric-colon-disagreement", "numeric-colon", "2027：", "fixed_label", true, true, false, true},
		{"weak-dingbat-agreement", "weak-whole", "❷", "fixed_label", false, false, false, true},
		{"weak-shared-id-repair", "weak-shared", "➁", "fixed_label", true, false, true, true},
		{"weak-shared-id-disagreement", "weak-shared", "3:16—", "fixed_label", false, true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var source GeometryDocument
			var pages []RecognitionPage
			var results []RecognitionResult
			if strings.HasPrefix(tc.variant, "weak-") {
				source, pages, results = splitTitleUnframedFixture(t, tc.prefix, "～", .12, tc.variant == "weak-shared", tc.segmented)
			} else {
				source, pages, results = splitTitleFooterFixture(t, tc.role, tc.variant, tc.segmented, true, true, "～", .14, "看見"+tc.prefix+"好的明天。")
			}
			calls := make([]int, 5)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload struct {
					Input []struct {
						Content []struct {
							Text string `json:"text"`
						} `json:"content"`
					} `json:"input"`
				}
				if json.NewDecoder(r.Body).Decode(&payload) != nil {
					t.Error("request")
					return
				}
				var input struct {
					Page int `json:"page"`
				}
				if json.Unmarshal([]byte(strings.TrimPrefix(payload.Input[0].Content[0].Text, "SOURCE DATA:\n")), &input) != nil || input.Page < 1 || input.Page > 5 {
					t.Error("page binding")
					return
				}
				calls[input.Page-1]++
				proposal := results[input.Page-1]
				proposal.Blocks = slices.Clone(proposal.Blocks)
				for i := range proposal.Blocks {
					block := &proposal.Blocks[i]
					if tc.disagree && input.Page == 2 && (block.Text == tc.prefix || tc.variant == "mixed-split" && block.Text == "、更") && (calls[1] == 1 || calls[1] == 4) {
						block.Role = "body_editor"
					}
					if tc.repair && tc.variant == "heading-boundary" && input.Page == 3 && block.Role == "body_title" && calls[2] == 1 {
						block.SectionKind = "sermon"
					}
					if tc.repair && tc.variant != "heading-boundary" && input.Page == 2 && block.Text == tc.prefix && block.Box.X < .3 && calls[1] == 1 {
						block.Role = "body_editor"
					}
					block.Text = ""
					block.Box = Box{}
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
			candidate, issues, err := runner.Run(t.Context(), job, source, pages, nil)
			if tc.disagree {
				if !errors.Is(err, ErrRecognition) || calls[1] != 4 || len(store.pages) != 1 {
					t.Fatal("disputed credit gained a verified receipt", calls, len(store.pages), err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			check := func(candidate DocumentCandidate, issues []ReviewIssue) {
				t.Helper()
				title := candidate.Document.Components[2].BodySection.Title
				wantTitle := "好的明天"
				if strings.HasPrefix(tc.variant, "numeric-small-") {
					wantTitle = "個新開始"
				}
				if privateBlockText(title) != wantTitle || slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
					return issue.BlockID == title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
				}) != tc.blocked {
					t.Fatal("footer review lost", issues)
				}
			}
			check(candidate, issues)
			wantCalls := []int{2, 2, 2, 2, 2}
			if tc.repair {
				if tc.variant == "heading-boundary" {
					wantCalls[2] = 4
				} else {
					wantCalls[1] = 4
				}
			}
			candidate, issues, err = runner.Run(t.Context(), job, source, pages, nil)
			if err != nil || !slices.Equal(calls, wantCalls) {
				t.Fatal("verified prefix was bought again", calls, err)
			}
			check(candidate, issues)
			old := store.pages[2]
			old.ProtocolSHA256 = previousAttributionRecognitionProtocol
			store.pages[2] = old
			if _, _, err = runner.Run(t.Context(), job, source, pages, nil); err == nil || !slices.Equal(calls, wantCalls) {
				t.Fatal("obsolete footer receipt was accepted or repurchased", calls, err)
			}
		})
	}
}

func TestRecognitionSplitTitlePartialSourceRangeOwnership(t *testing.T) {
	for _, firstRole := range []string{"body_editor", "body_paragraph"} {
		t.Run(firstRole, func(t *testing.T) {
			source, _, results := splitTitleFixture(t, "fixed_label", true, true, "～", false, .14, "看見更美、更好的明天。")
			page := &source.Pages[1]
			for i := range page.Texts {
				if page.Texts[i].Text == "美" {
					page.Texts[i].Text = "甲更美、更"
					page.Texts[i].Box = Box{X: .12, Y: .89, Width: .10, Height: .02}
					for j, point := range []rune(page.Texts[i].Text) {
						page.Glyphs = append(page.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: .12 + .02*float64(j), Y: .89, Width: .02, Height: .02}})
					}
				}
			}
			for i := range page.Frames {
				if page.Frames[i].Box.Y == .89 {
					page.Frames[i].Box.Width = .08
				}
			}
			pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
			if err != nil {
				t.Fatal(err)
			}
			var native RecognitionText
			for _, part := range pages[1].Native {
				if part.Text == "甲更美、更" {
					native = part
				}
			}
			if len(native.Characters) != 5 {
				t.Fatal("fixture lost native offsets", native)
			}
			blocks := results[1].Blocks
			for i, block := range blocks {
				if block.Text != "美" {
					continue
				}
				parts := []RecognitionBlock{
					{Mode: "native", Role: firstRole, Group: "article", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: native.ID, Start: 0, End: 1}}},
					{Mode: "native", Role: "fixed_label", Group: "fixed", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: native.ID, Start: 1, End: 5}}},
				}
				for j := range parts {
					var ok bool
					parts[j].Text, parts[j].Box, ok = recognitionNativeValue(pages[1], parts[j])
					if !ok {
						t.Fatal("partial source range materialization", parts[j])
					}
				}
				results[1].Blocks = slices.Replace(blocks, i, i+1, parts...)
				break
			}
			first, ok := recognitionSemanticSHA256(pages[1], results[1])
			if !ok || !validMaterializedRecognition(pages[1], results[1]) {
				t.Fatal("invalid partial fixture")
			}
			candidate, issues, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
			if err != nil {
				t.Fatal(err)
			}
			title := candidate.Document.Components[2].BodySection.Title
			if privateBlockText(title) != "好的明天" || !slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
				return issue.BlockID == title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
			}) {
				t.Fatal("omitted interval was lost inside a retained/credit source", privateBlockText(title), issues)
			}
			for i := range results[1].Blocks {
				if results[1].Blocks[i].Text == "更美、更" {
					results[1].Blocks[i].Role = "body_editor"
				}
			}
			second, ok := recognitionSemanticSHA256(pages[1], results[1])
			if !ok || first == second {
				t.Fatal("source interval changed ownership without a receipt change")
			}
			candidate, issues, err = assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
			if err != nil {
				t.Fatal(err)
			}
			title = candidate.Document.Components[2].BodySection.Title
			if privateBlockText(title) != "好的明天" || slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
				return issue.BlockID == title.ID && issue.Code == "ambiguous_body_heading"
			}) {
				t.Fatal("agreed native credit became title review", issues)
			}
		})
	}
}

func TestNumericTitleReviewWithoutFrameOrRepeat(t *testing.T) {
	for _, prior := range []bool{false, true} {
		for _, next := range []bool{false, true} {
			for _, segmented := range []bool{false, true} {
				t.Run(fmt.Sprintf("%t/%t/%t", prior, next, segmented), func(t *testing.T) {
					source, pages, results := splitTitleFooterFixture(t, "fixed_label", "numeric-small-same-value", segmented, prior, next, "～", .14, "今天有盼望。")
					candidate, issues, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
					if err != nil {
						t.Fatal(err)
					}
					title := candidate.Document.Components[2].BodySection.Title
					if privateBlockText(title) != "個新開始" || !slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
						return issue.BlockID == title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
					}) {
						t.Fatal("numeric title prefix disappeared without review", privateBlockText(title), issues)
					}
				})
			}
		}
	}
}

func splitTitleUnframedFixture(t *testing.T, prefix, separator string, x float64, sharedID, segmented bool) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	source, pages, results := splitTitleFooterFixture(t, "fixed_label", "page-number", segmented, false, false, separator, x, "今天有盼望。")
	prior := &source.Pages[1]
	index := slices.IndexFunc(prior.Texts, func(part GeometryText) bool { return part.Text == "美" })
	part := &prior.Texts[index]
	part.Text = prefix
	part.Box.Width = .02 * float64(utf8.RuneCountInString(prefix))
	if sharedID {
		part.Text = "甲" + prefix
		part.Box.X -= .02
		part.Box.Width += .02
		for j, point := range []rune(part.Text) {
			prior.Glyphs = append(prior.Glyphs, GeometryGlyph{Text: string(point), Box: Box{X: part.Box.X + .02*float64(j), Y: part.Box.Y, Width: .02, Height: .02}})
		}
	}
	native := pages[1].Native[slices.IndexFunc(pages[1].Native, func(n RecognitionText) bool { return n.Text == "美" })]
	prepared, err := PrepareRecognitionPages(source, recognitionRasters(t, 5))
	if err != nil {
		t.Fatal(err)
	}
	blocks := results[1].Blocks
	for j, block := range blocks {
		if !slices.Contains(block.SourceIDs, native.ID) {
			continue
		}
		if sharedID {
			blocks = slices.Replace(blocks, j, j+1,
				RecognitionBlock{Mode: "native", Role: "body_paragraph", Group: "article", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: native.ID, Start: 0, End: 1}}},
				RecognitionBlock{Mode: "native", Role: "fixed_label", Group: "fixed", SourceIDs: []string{}, SourceRanges: []RecognitionSourceRange{{ID: native.ID, Start: 1, End: utf8.RuneCountInString(part.Text)}}})
		}
		break
	}
	for j := range blocks {
		block := &blocks[j]
		var ok bool
		block.Text, block.Box, ok = recognitionNativeValue(prepared[1], *block)
		if !ok {
			t.Fatal("fixture lost exact source geometry", block)
		}
	}
	results[1].Blocks = blocks
	if !validMaterializedRecognition(prepared[1], results[1]) {
		t.Fatal("invalid prefix source assignment")
	}
	return source, prepared, results
}

func TestUnframedTitleSourceBoundaryMatrix(t *testing.T) {
	for _, prefix := range []string{"❷", "➁", "⓶", "２", "2027：", "3:16—", "美", "2"} {
		for _, separator := range []string{"~", "～", "〜"} {
			for _, x := range []float64{.12, .12000000000000001} {
				for _, sharedID := range []bool{false, true} {
					for _, segmented := range []bool{false, true} {
						t.Run(fmt.Sprintf("%s/%s/%.17g/%t/%t", prefix, separator, x, sharedID, segmented), func(t *testing.T) {
							source, pages, results := splitTitleUnframedFixture(t, prefix, separator, x, sharedID, segmented)
							candidate, issues, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
							if err != nil {
								t.Fatal(err)
							}
							title := candidate.Document.Components[2].BodySection.Title
							if privateBlockText(title) != "好的明天" || !slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
								return issue.BlockID == title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
							}) {
								t.Fatal("omitted prefix not protected by review", privateBlockText(title), issues)
							}
						})
					}
				}
			}
		}
	}
}

func TestSplitTitleRequiresCompleteFrameCoverage(t *testing.T) {
	for _, tc := range []struct {
		name           string
		page           int
		dx, dy, dw, dh float64
		restore        bool
	}{
		{"aligned", 2, 0, 0, 0, 0, true},
		{"prior-up", 1, 0, -.015, 0, 0, false},
		{"prior-down", 1, 0, .015, 0, 0, false},
		{"next-up", 2, 0, -.015, 0, 0, false},
		{"next-down", 2, 0, .015, 0, 0, false},
		{"next-left-clipped", 2, .04, 0, -.04, 0, false},
		{"prior-containing-height", 1, 0, -.005, 0, .01, true},
		{"next-containing-height", 2, 0, -.005, 0, .01, true},
		{"measurement-tolerance", 2, 0, .001, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, pages, results := splitTitleFixture(t, "fixed_label", true, true, "～", false, .14)
			for j := range source.Pages[tc.page].Frames {
				frame := &source.Pages[tc.page].Frames[j]
				if frame.Element == "bodyHeadingFrame" && (tc.page == 1 && frame.Box.Y == .89 || tc.page == 2 && frame.Box.Y == .08) {
					frame.Box.X += tc.dx
					frame.Box.Y += tc.dy
					frame.Box.Width += tc.dw
					frame.Box.Height += tc.dh
				}
			}
			var err error
			pages, err = PrepareRecognitionPages(source, recognitionRasters(t, 5))
			if err != nil {
				t.Fatal(err)
			}
			candidate, issues, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
			if err != nil {
				t.Fatal(err)
			}
			title := candidate.Document.Components[2].BodySection.Title
			blocking := slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
				return issue.BlockID == title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
			})
			want := "好的明天"
			if tc.restore {
				want = "美" + want
			}
			if privateBlockText(title) != want || blocking == tc.restore {
				t.Fatal("strict frame coverage did not control restoration", privateBlockText(title), issues)
			}
		})
	}
}

func TestCrossPageAttributionBlindReads(t *testing.T) {
	for _, separator := range []string{"~", "～", "〜"} {
		for _, segmented := range []bool{false, true} {
			for _, strong := range []bool{false, true} {
				for _, mode := range []string{"legitimate", "omitted-agreed", "omitted-repaired", "omitted-disagreement"} {
					t.Run(fmt.Sprintf("%s/%t/%t/%s", separator, segmented, strong, mode), func(t *testing.T) {
						prose := "今天有盼望。"
						if strong {
							prose = "看見美好的明天。"
						}
						source, pages, results := splitTitleFixture(t, "fixed_label", strong, strong, separator, segmented, .14, prose)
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
								t.Error("page binding")
								return
							}
							calls[input.Page-1]++
							proposal := results[input.Page-1]
							proposal.Blocks = slices.Clone(proposal.Blocks)
							for i := range proposal.Blocks {
								block := &proposal.Blocks[i]
								if input.Page == 3 && mode != "legitimate" {
									if block.Role == "body_separator" {
										block.Role, block.Group = "fixed_label", "fixed"
									}
									if block.Role == "body_speaker" {
										block.Role, block.Group = "fixed_label", "fixed"
										if (mode == "omitted-repaired" || mode == "omitted-disagreement") && calls[2] == 1 || mode == "omitted-disagreement" && calls[2] == 4 {
											block.Role = "body_editor"
										}
									}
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
						candidate, issues, err := runner.Run(t.Context(), job, source, pages, nil)
						if mode == "omitted-disagreement" {
							if !errors.Is(err, ErrRecognition) || calls[2] != 4 || len(store.pages) != 2 {
								t.Fatal("conflicting attribution verified", calls, len(store.pages), err)
							}
							return
						}
						if err != nil {
							t.Fatal(err)
						}
						check := func(candidate DocumentCandidate, issues []ReviewIssue) {
							t.Helper()
							body := candidate.Document.Components[2].BodySection
							want, blocking := "好的明天", true
							if mode == "legitimate" && strong && !segmented {
								want, blocking = "美好的明天", false
							}
							if privateBlockText(body.Title) != want || slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
								return issue.BlockID == body.Title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
							}) != blocking {
								t.Fatal("unproven attribution allowed restoration or escaped review", privateBlockText(body.Title), issues)
							}
							if (len(body.Contributors) > 0) != (mode == "legitimate") {
								t.Fatal("speaker role was guessed or lost", body.Contributors)
							}
						}
						check(candidate, issues)
						wantCalls := []int{2, 2, 2, 2, 2}
						if mode == "omitted-repaired" {
							wantCalls[2] = 4
						}
						candidate, issues, err = runner.Run(t.Context(), job, source, pages, nil)
						if err != nil || !slices.Equal(calls, wantCalls) {
							t.Fatal("verified page was repurchased or disagreement skipped", calls, err)
						}
						check(candidate, issues)
						old := store.pages[3]
						old.ProtocolSHA256 = previousAttributionRecognitionProtocol
						store.pages[3] = old
						if _, _, err = runner.Run(t.Context(), job, source, pages, nil); err == nil || !slices.Equal(calls, wantCalls) {
							t.Fatal("obsolete attribution receipt was accepted or repurchased", calls, err)
						}
					})
				}
			}
		}
	}
}

func TestOmittedAttributionWithoutTitlePrefix(t *testing.T) {
	source, pages, results := splitTitleFixture(t, "body_editor", false, false, "～", true, .14, "今天有盼望。")
	for i := range results[2].Blocks {
		block := &results[2].Blocks[i]
		if block.Role == "body_separator" || block.Role == "body_speaker" {
			block.Role, block.Group = "fixed_label", "fixed"
		}
	}
	candidate, issues, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(5).LayoutManifest.Assets, "v13")
	if err != nil {
		t.Fatal(err)
	}
	title := candidate.Document.Components[2].BodySection.Title
	if privateBlockText(title) != "好的明天" || !slices.ContainsFunc(issues, func(issue ReviewIssue) bool {
		return issue.BlockID == title.ID && issue.Code == "ambiguous_body_heading" && issue.Blocking
	}) {
		t.Fatal("omitted separator and speaker were not reviewed", privateBlockText(title), issues)
	}
}
