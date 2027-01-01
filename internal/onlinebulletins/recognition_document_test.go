package onlinebulletins

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func recognitionDocumentFixture(t *testing.T) (GeometryDocument, []RecognitionPage, []RecognitionResult) {
	t.Helper()
	source := candidateGeometry()
	for i := range source.Pages[0].Texts {
		if source.Pages[0].Texts[i].Text == "本週金句" {
			source.Pages[0].Texts[i].Text = "其他標籤"
		}
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, 4))
	if err != nil {
		t.Fatal(err)
	}
	var results []RecognitionResult
	for _, page := range pages {
		result := RecognitionResult{Page: page.Page, Blocks: []RecognitionBlock{}, UnassignedIDs: []string{}}
		for _, part := range page.Native {
			role := "fixed_label"
			switch {
			case strings.Contains(part.Text, "KEEP_welcome"):
				role = "cover_welcome"
			case strings.Contains(part.Text, "KEEP_song"):
				role = "cover_worship"
			case strings.Contains(part.Text, "KEEP_work"):
				role = "cover_work"
			case strings.Contains(part.Text, "KEEP_question"):
				role = "cover_word"
			case strings.Contains(part.Text, "KEEP_verse"):
				role = "cover_verse"
			case page.Page == 2 && part.Text == "主題":
				role = "body_title"
			case strings.Contains(part.Text, "KEEP_body"):
				role = "body_paragraph"
			case strings.Contains(part.Text, "KEEP_hymn"):
				role = "hymn_title"
			case strings.Contains(part.Text, "KEEP_lyric"):
				role = "hymn_verse"
			case strings.Contains(part.Text, "KEEP_summary"):
				role = "back_summary"
			case strings.Contains(part.Text, "KEEP_announcement"):
				role = "announcement"
			case strings.Contains(part.Text, "KEEP_prayer"):
				role = "prayer"
			}
			kind := ""
			if role == "body_title" {
				kind = "sermon"
			}
			group := part.ID
			if strings.HasPrefix(role, "body_") {
				group = "article"
			}
			if strings.HasPrefix(role, "hymn_") {
				group = "song"
			}
			result.Blocks = append(result.Blocks, RecognitionBlock{SectionKind: kind, Mode: "native", Role: role, Group: group, Text: part.Text, SourceIDs: []string{part.ID}, Box: part.Box})
		}
		results = append(results, result)
	}
	return source, pages, results
}

func TestAssembleRecognitionDoesNotUseLegacyCoverParser(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	// The LLM result is authoritative for semantics even without a legacy verse label.

	candidate, issues, err := AssembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets)
	if err != nil || candidate.Document == nil {
		t.Fatal("full recognition did not form a document", err, issues)
	}
	document := *candidate.Document
	for _, part := range source.Pages[2].Texts {
		if part.Text == "小組詩歌" {
			found := false
			for _, slot := range document.LayoutManifest.Pages[2].FixedSlots {
				if slot.Element == "hymnLabel" {
					found = slot.Box.X == part.Box.X && slot.Box.Y == part.Box.Y
				}
			}
			if !found {
				t.Fatal("hymn label must retain its measured source position")
			}
		}
	}
	for page, elements := range map[int][]string{0: {"title", "subtitle"}, 1: {"title", "subtitle", "topRule"}} {
		for _, element := range elements {
			found := false
			for _, slot := range document.LayoutManifest.Pages[page].FixedSlots {
				found = found || slot.Element == element
			}
			if !found {
				t.Fatal("canonical header omitted", page, element)
			}
		}
	}

	if _, err := ValidateDocument(document); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(document)
	if !strings.Contains(string(data), "KEEP_body") || !strings.Contains(string(data), "KEEP_verse") || strings.Contains(string(data), "DROP_roster") {
		t.Fatal("source content lost or private content retained")
	}
	if len(document.Components) != 6 || document.LayoutManifest.RendererVersion != "v11" {
		t.Fatal("existing document contract not preserved")
	}
}

func TestAssembleRecognitionRejectsMissingOrTamperedSource(t *testing.T) {
	for _, name := range []string{"missing_page", "duplicate_id", "rewritten_native", "wrong_checksum", "unassigned", "missing_native_line", "changed_native_line"} {
		t.Run(name, func(t *testing.T) {
			source, pages, results := recognitionDocumentFixture(t)
			switch name {
			case "missing_page":
				results = results[:3]
			case "duplicate_id":
				results[0].Blocks = append(results[0].Blocks, results[0].Blocks[0])
			case "rewritten_native":
				results[0].Blocks[0].Text = "改字"
			case "wrong_checksum":
				pages[0].SourceSHA256 = strings.Repeat("b", 64)
			case "missing_native_line":
				pages[1].Native[0].SourceLine = 0
			case "changed_native_line":
				pages[1].Native[0].SourceLine++
			case "unassigned":
				results[0].UnassignedIDs = []string{results[0].Blocks[0].SourceIDs[0]}
				results[0].Blocks = results[0].Blocks[1:]
			}
			if _, _, err := AssembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets); err == nil {
				t.Fatal("incomplete source accepted")
			}
		})
	}
}

func TestRecognitionUsesActualGlyphBoundsInsteadOfLegacyColumnCutoff(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	for i := range source.Pages[1].Texts {
		if strings.Contains(source.Pages[1].Texts[i].Text, "KEEP_body") {
			source.Pages[1].Texts[i].Box.Width = .82
		}
	}
	for i := range pages[1].Native {
		if strings.Contains(pages[1].Native[i].Text, "KEEP_body") {
			pages[1].Native[i].Box.Width = .82
		}
	}
	for i := range results[1].Blocks {
		if results[1].Blocks[i].Role == "body_paragraph" {
			results[1].Blocks[i].Box.Width = .82
		}
	}
	if _, _, err := AssembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets); err != nil {
		t.Fatal("legacy column cutoff blocked recognised content", err)
	}
}

func TestRecognitionKeepsLateSubheadingsInReadingOrder(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	for i, text := range []string{"後段小標一", "後段小標二"} {
		box := Box{X: .155, Y: .4 + float64(i)*.04, Width: .5, Height: .015}
		source.Pages[1].Texts = append(source.Pages[1].Texts, GeometryText{Text: text, Box: box, FontFamily: "MingLiU", FontSize: 12})
		id := fmt.Sprintf("p2-t%d", len(pages[1].Native)+i+1)
		results[1].Blocks = append(results[1].Blocks, RecognitionBlock{Mode: "native", Role: "body_subtitle", Group: "article", Text: text, SourceIDs: []string{id}, Box: box})
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, len(source.Pages)))
	if err != nil {
		t.Fatal(err)
	}
	candidate, _, err := AssembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets)
	if err != nil {
		t.Fatal(err)
	}
	body := candidate.Document.Components[1].BodySection
	if body.Subtitle != nil || len(body.Blocks) != 3 {
		t.Fatal("late subheading moved ahead of article text")
	}
}

func TestRecognitionIllustrationRequiresOwnedBytesAndTrustedBounds(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	candidate, _, err := AssembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets)
	if err != nil {
		t.Fatal(err)
	}
	box := Box{X: .2, Y: .5, Width: .3, Height: .1}
	candidate.Evidence.Pages[1].Images = []GeometryImage{{SHA256: strings.Repeat("f", 64), Box: box}}
	parts, err := CatalogParts(candidate.Evidence)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	for _, part := range parts {
		if part.Kind == "image" {
			id = part.ID
		}
	}
	recognized := []RecognitionResult{{Page: 2, Blocks: []RecognitionBlock{{Role: "illustration", ImageIDs: []string{id}, Box: Box{X: .9, Y: .9, Width: .1, Height: .1}}}}}
	if err := attachRecognitionImages(&candidate, recognized, nil); err == nil {
		t.Fatal("missing owned image silently dropped")
	}
	image := SourceImage{AssetID: "b08a80e8-6388-4166-9a2a-23d336f74b7b", SHA256: strings.Repeat("e", 64), SizeBytes: 128}
	if err := attachRecognitionImages(&candidate, recognized, map[string]SourceImage{id: image}); err != nil {
		t.Fatal(err)
	}
	pictures := DocumentIllustrations(*candidate.Document)
	if len(pictures) != 1 || pictures[0].Box != box || pictures[0].AssetID != image.AssetID {
		t.Fatal("model replaced source image authority")
	}
}

func TestRecognitionRemovesOnlyCodeOwnedCoverLabel(t *testing.T) {
	input := []GeometryText{{Text: "一、Wel"}, {Text: "come：原稿內容"}}
	trimmed := recognitionContentParts(input, "cover_welcome")
	if len(trimmed) != 1 || trimmed[0].Text != "原稿內容" || input[1].Text != "come：原稿內容" {
		t.Fatal("fixed label or immutable source changed")
	}
	body := recognitionContentParts(input, "body_paragraph")
	if len(body) != 2 || body[0].Text != input[0].Text {
		t.Fatal("body prose was stripped")
	}
}

func TestRecognitionHymnNumberMayPrecedeItsTitle(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	for i := range results[2].Blocks {
		b := &results[2].Blocks[i]
		if b.Role == "fixed_label" {
			b.Role, b.Group = "hymn_number", "song"
			break
		}
	}
	candidate, _, err := AssembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets)
	if err != nil || candidate.Document == nil {
		t.Fatal("number above title rejected", err)
	}
	for _, component := range candidate.Document.Components {
		if component.HymnLyrics != nil {
			if len(component.HymnLyrics.Hymns) != 1 || component.HymnLyrics.Hymns[0].Number == nil {
				t.Fatal("number assigned to a different hymn")
			}
		}
	}
}

func TestRecognitionFramedTopicWithinArticle(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	for i, role := range []string{"body_topic", "body_quote", "body_topic"} {
		text := fmt.Sprintf("測試段落%d", i+1)
		box := Box{X: .155, Y: .4 + float64(i)*.04, Width: .2, Height: .015}
		source.Pages[1].Texts = append(source.Pages[1].Texts, GeometryText{Text: text, Box: box, FontFamily: "MingLiU", FontSize: 12})
		source.Pages[1].Frames = append(source.Pages[1].Frames, GeometryFrame{Element: "bodyHeadingFrame", Box: box})
		id := fmt.Sprintf("p2-t%d", len(pages[1].Native)+i+1)
		results[1].Blocks = append(results[1].Blocks, RecognitionBlock{Mode: "native", Role: role, Group: "article", Text: text, SourceIDs: []string{id}, Box: box})
	}
	pages, err := PrepareRecognitionPages(source, recognitionRasters(t, len(source.Pages)))
	if err != nil {
		t.Fatal(err)
	}
	candidate, _, err := AssembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets)
	if err != nil {
		t.Fatal(err)
	}
	content, err := ProjectMemberContent(*candidate.Document)
	if err != nil {
		t.Fatal(err)
	}
	body := content.Components[1].BodySection
	if len(body.Blocks) != 4 || len(content.TopicBlockIDs) != 2 || content.TopicBlockIDs[0] != body.Blocks[1].ID || content.TopicBlockIDs[1] != body.Blocks[3].ID {
		t.Fatalf("topics or article order changed: %v", content.TopicBlockIDs)
	}
	if content.PDFPageStarts[body.Title.Sentences[0].ID] != 2 || body.Blocks[1].Sentences[0].Source != nil {
		t.Fatal("missing page start or leaked source evidence")
	}
}

func TestV13NativeQuotedScripturePreservesOnlySourceEmphasis(t *testing.T) {
	for _, tc := range []struct {
		role, xml, want string
		quote           bool
	}{
		{"body_quote", "約翰福音三章十六節：經文<b>重𠮷</b>。", "scripture:約翰福音三章十六節：經文|emphasis:重𠮷|scripture:。", true},
		{"body_paragraph", "<b>約翰福音三章十六節：經文。</b>", "emphasis:約翰福音三章十六節：經文。", true},
		{"cover_verse", "一般<b>粗體</b>。", "scripture:一般|emphasis:粗體|scripture:。", false},
		{"body_quote", "一般引言<b>不是經文</b>。", "body:一般引言不是經文。", false},
		{"body_paragraph", "提到約翰福音三章十六節：<b>分享</b>。", "body:提到約翰福音三章十六節：分享。", false},
	} {
		t.Run(tc.role+"/"+tc.want, func(t *testing.T) {
			fixture := `<pdf2xml><page number="1" width="595" height="841"><fontspec id="0" size="16" family="MingLiU"/><text top="100" left="60" width="160" height="24" font="0">` + tc.xml + `</text></page></pdf2xml>`
			geo, err := parseGeometryXML(strings.NewReader(fixture), []Page{{ID: "page-1", Width: 595, Height: 841}})
			if err != nil {
				t.Fatal(err)
			}
			lines, err := sourceLines(geo.Pages[0], false)
			if err != nil {
				t.Fatal(err)
			}
			next, slots, _, err := buildParagraphBlock("body", 1, lines, true, recognitionScriptureRole(tc.role, lines, false))
			if err != nil {
				t.Fatal(err)
			}
			old, priorSlots, _, err := buildParagraphBlock("body", 1, lines, true, "")
			if err != nil {
				t.Fatal(err)
			}
			var runs []string
			for _, span := range next.Sentences[0].Spans {
				runs = append(runs, span.FontRole+":"+span.Text)
			}
			if next.ScriptureQuote != tc.quote || strings.Join(runs, "|") != tc.want || next.Sentences[0].ID != old.Sentences[0].ID || !reflect.DeepEqual(slots, priorSlots) || old.ScriptureQuote || len(old.Sentences[0].Spans) != 1 {
				t.Fatalf("source styles/identity mismatch: %v", runs)
			}
		})
	}
}

func TestV13RecognitionProjectsAndRetainsVerifiedQuoteOnUnchangedEdits(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	const citation = "約翰福音三章十六節：這是引文。"
	for i, part := range source.Pages[1].Texts {
		if strings.Contains(part.Text, "KEEP_body") {
			source.Pages[1].Texts[i].Text = citation
			source.Pages[1].Texts[i].FontFamily = "Aptos-Bold"
		}
	}
	for i, part := range pages[1].Native {
		if strings.Contains(part.Text, "KEEP_body") {
			pages[1].Native[i].Text = citation
		}
	}
	for i, b := range results[1].Blocks {
		if b.Role == "body_paragraph" {
			results[1].Blocks[i].Text = citation
		}
	}
	candidate, _, err := assembleRecognition(source, pages, results, candidateIssue(), ConversionTemplateSettings(), validDocument(4).LayoutManifest.Assets, "v13")
	if err != nil {
		t.Fatal(err)
	}
	doc := *candidate.Document
	member, err := ProjectMemberContent(doc)
	if err != nil {
		t.Fatal(err)
	}
	block := &member.Components[1].BodySection.Blocks[0]
	if member.LayoutManifest.RendererArtifactSha256 != RendererV13SHA256 || !block.ScriptureQuote || block.Sentences[0].Spans[0].FontRole != "emphasis" {
		t.Fatal("projection lost the all-emphasis quotation")
	}
	// Older staff clients omit the new optional field. The CMS restores its own
	// recognition result when the matching source paragraph is unchanged.
	block.ScriptureQuote = false
	draft, err := EditComponents(doc, member.Components)
	if err != nil || !draft.Components[1].BodySection.Blocks[0].ScriptureQuote {
		t.Fatal("source quotation lost during an unrelated edit", err)
	}
	block.Sentences[0].Spans[0].Text = "目前正文。"
	block.ScriptureQuote = true
	draft, err = EditComponents(doc, member.Components)
	if err != nil || draft.Components[1].BodySection.Blocks[0].ScriptureQuote {
		t.Fatal("stale quotation after replacing the source text", err)
	}
}

func TestV13NativeVerseContinuationRequiresCitedArticleAndQuotationFonts(t *testing.T) {
	fixture := `<pdf2xml><page number="1" width="595" height="841"><fontspec id="0" size="16" family="DFKaiShu"/><text top="100" left="60" width="55" height="24" font="0">5–12</text><text top="100" left="116" width="260" height="24" font="0">節：通常<b>加粗</b>內容。</text></page></pdf2xml>`
	geo, err := parseGeometryXML(strings.NewReader(fixture), []Page{{ID: "page-1", Width: 595, Height: 841}})
	if err != nil {
		t.Fatal(err)
	}
	lines, err := sourceLines(geo.Pages[0], false)
	if err != nil {
		t.Fatal(err)
	}
	if got := recognitionScriptureRole("body_paragraph", lines, false); got != "" {
		t.Fatal("uncited article marked as scripture")
	}
	context := recognitionScriptureRole("body_paragraph", lines, true)
	block, _, _, err := buildParagraphBlock("body", 1, lines, true, context)
	if err != nil || !block.ScriptureQuote || len(block.Sentences[0].Spans) != 3 || block.Sentences[0].Spans[1].FontRole != "emphasis" || block.Sentences[0].Spans[1].Text != "加粗" {
		t.Fatal("numbered quotation lost native emphasis", err)
	}
	lines[0].parts[1].FontFamily = "MingLiU"
	if got := recognitionScriptureRole("body_paragraph", lines, true); got != "" {
		t.Fatal("ordinary continuation prose marked as scripture")
	}
}
