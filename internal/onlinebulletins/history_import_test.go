package onlinebulletins_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	ob "github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins/historyfixture"
)

func TestStructuredHistoryDraft(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	src := ob.HistoryExtractionSource{Number: 1500, Date: "2022-02-20", AssetID: strings.Repeat("c", 32), SHA: strings.Repeat("a", 64)}
	md := ob.CanonicalMetadata{Date: src.Date, IssueNumber: src.Number, Title: "Example"}
	fresh := func() ob.HistoryDraftInput { return historyfixture.Input(src, 5) }
	in := fresh()
	doc, plan, err := ob.BuildHistoryDraft(id, in, md)
	if err != nil || len(plan) != 64 || doc.SourceAssetChecksum != src.SHA || doc.TemplateSnapshot == nil || doc.LayoutManifest.LayoutValidationHash != "" || doc.Components[0].Cover.Welcome[0].Sentences[0].Source == nil {
		t.Fatal("missing private draft", err)
	}
	if in.Components[0].Cover.Welcome[0].Sentences[0].Source != nil {
		t.Fatal("mutated caller")
	}
	in.DryRun = false
	in.PlanHash = plan
	_, next, err := ob.BuildHistoryDraft(id, in, md)
	if err != nil || next != plan {
		t.Fatal("preview mismatch")
	}
	for name, mutate := range map[string]func(*ob.HistoryDraftInput){
		"lost evidence":    func(x *ob.HistoryDraftInput) { x.Provenance = x.Provenance[1:] },
		"unknown location": func(x *ob.HistoryDraftInput) { x.Provenance[0].BlockID = "missing" },
		"partial scalar":   func(x *ob.HistoryDraftInput) { x.Provenance[0].End = 1 },
		"gap":              func(x *ob.HistoryDraftInput) { x.Provenance[0].Start = 1 },
		"wrong region":     func(x *ob.HistoryDraftInput) { x.Provenance[0].Page = 2 },
		"invalid paper":    func(x *ob.HistoryDraftInput) { x.Pages[0].Width = 0 },
		"unverified source": func(x *ob.HistoryDraftInput) {
			x.Components[0].Cover.Welcome[0].Sentences[0].Source = &ob.SourceLocation{}
		},
		"illustration": func(x *ob.HistoryDraftInput) { x.Components[0].Illustrations = []ob.Illustration{{}} },
		"non-history":  func(x *ob.HistoryDraftInput) { x.Source.Number = 1739 },
		"duplicate":    func(x *ob.HistoryDraftInput) { x.Provenance = append(x.Provenance, x.Provenance[0]) },
	} {
		t.Run(name, func(t *testing.T) {
			x := fresh()
			mutate(&x)
			if _, _, err := ob.BuildHistoryDraft(id, x, md); err == nil {
				t.Fatal("accepted invalid history")
			}
		})
	}
	for _, mutate := range []func(*ob.HistoryDraftInput){
		func(x *ob.HistoryDraftInput) { x.FailedJobID = id },
		func(x *ob.HistoryDraftInput) { x.CanonicalVersion++ },
		func(x *ob.HistoryDraftInput) { x.Source.SHA = strings.Repeat("b", 64) },
		func(x *ob.HistoryDraftInput) { x.Components[0].Cover.Welcome[0].Sentences[0].Spans[0].Text = "測試" },
	} {
		x := fresh()
		mutate(&x)
		if _, h, e := ob.BuildHistoryDraft(id, x, md); e != nil || h == plan {
			t.Fatal("missing plan binding", e)
		}
	}
}

func TestHistoryExtractorDraftPins(t *testing.T) {
	src := ob.HistoryExtractionSource{Number: 1500, Date: "2022-02-20", AssetID: strings.Repeat("c", 32), SHA: strings.Repeat("a", 64)}
	in := historyfixture.Input(src, 5)
	md := ob.CanonicalMetadata{Date: src.Date, IssueNumber: src.Number, Title: "Example"}
	doc := ob.Document{}
	checksum := func() string {
		t.Helper()
		hash, err := ob.HistoryImportChecksum(in, md, doc)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	for expected, job := range []string{"", "018f47d2-e5d1-4f3f-8f18-6c8e32621f79"} {
		in.FailedJobID = job
		// Keep pre-existing previews and receipts bound to their original wire format.
		legacy, err := json.Marshal(struct {
			Version   int64
			Source    ob.HistoryExtractionSource
			FailedJob string
			Metadata  ob.CanonicalMetadata
			Draft     ob.Document
			Locations []ob.HistoryOrigin
		}{in.CanonicalVersion, src, job, md, doc, in.Provenance})
		if err != nil || in.ExpectedVersion() != int64(expected) || checksum() != fmt.Sprintf("%x", sha256.Sum256(legacy)) {
			t.Fatal("changed legacy import", err)
		}
	}
	pin := ob.HistoryExtractorDraft{DocumentID: "018f47d2-e5d1-4f3f-8f18-6c8e32621f76", Version: 7, BaseRevision: 1, LocalRevision: 3,
		ExtractionJobID: "018f47d2-e5d1-4f3f-8f18-6c8e32621f77", LayoutJobID: "018f47d2-e5d1-4f3f-8f18-6c8e32621f78"}
	in.ExtractorDraft = &pin
	if in.Valid() {
		t.Fatal("mixed modes")
	}
	in.FailedJobID = ""
	if !in.Valid() || in.ExpectedVersion() != pin.Version {
		t.Fatal("invalid extractor mode")
	}
	hash := checksum()
	in.DryRun, in.PlanHash = false, hash
	if checksum() != hash {
		t.Fatal("commit changed preview")
	}
	for name, change := range map[string]func(*ob.HistoryExtractorDraft){
		"version":           func(p *ob.HistoryExtractorDraft) { p.Version = 1 },
		"version overflow":  func(p *ob.HistoryExtractorDraft) { p.Version = math.MaxInt64 },
		"revision overflow": func(p *ob.HistoryExtractorDraft) { p.LocalRevision = math.MaxInt64 },
		"no local draft":    func(p *ob.HistoryExtractorDraft) { p.LocalRevision = 1 },
		"no base":           func(p *ob.HistoryExtractorDraft) { p.BaseRevision = 0 },
		"later base":        func(p *ob.HistoryExtractorDraft) { p.BaseRevision = 2 },
		"document":          func(p *ob.HistoryExtractorDraft) { p.DocumentID = strings.ToUpper(p.DocumentID) },
		"zero":              func(p *ob.HistoryExtractorDraft) { p.LayoutJobID = "00000000-0000-0000-0000-000000000000" },
		"job":               func(p *ob.HistoryExtractorDraft) { p.ExtractionJobID = "missing" },
		"same job":          func(p *ob.HistoryExtractorDraft) { p.LayoutJobID = p.ExtractionJobID },
		"job is document":   func(p *ob.HistoryExtractorDraft) { p.ExtractionJobID = p.DocumentID },
	} {
		t.Run(name, func(t *testing.T) {
			copyPin := pin
			change(&copyPin)
			in.ExtractorDraft = &copyPin
			if in.Valid() || checksum() == hash {
				t.Fatal("invalid or unbound extractor pin")
			}
		})
	}
}

func TestHistoricalCoverWithoutVerse(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	src := ob.HistoryExtractionSource{Number: 971, Date: "2012-01-01", AssetID: strings.Repeat("c", 32), SHA: strings.Repeat("a", 64)}
	md := ob.CanonicalMetadata{Date: src.Date, IssueNumber: src.Number, Title: "Example"}
	in := historyfixture.Input(src, 5)
	cv := in.Components[0].Cover
	verse := cv.WeeklyVerses[0].ID
	cv.WeeklyVerses = []ob.Block{}
	for i, l := range in.Provenance {
		if l.BlockID == verse {
			in.Provenance = append(in.Provenance[:i], in.Provenance[i+1:]...)
			break
		}
	}
	reject := func(issue string, input ob.HistoryDraftInput, meta ob.CanonicalMetadata) {
		t.Helper()
		if _, _, err := ob.BuildHistoryDraft(issue, input, meta); err == nil {
			t.Fatal("accepted an unsupported verse omission")
		}
	}
	// Simulate a one-line excerpt followed by two announcements and a prayer.
	for i, name := range []string{"news-one", "news-two", "prayer"} {
		component := &in.Components[4+i/2]
		block := ob.Block{ID: name, Style: ob.ParagraphStyle{FontSize: 12, LineHeight: 16},
			Sentences: []ob.Sentence{{ID: name + "-sentence", Spans: []ob.Span{{Text: "例文", FontRole: "body"}}}}}
		component.Items = append(component.Items, ob.Item{ID: name + "-item", Blocks: []ob.Block{block}})
		in.Provenance = append(in.Provenance, ob.HistoryOrigin{BlockID: name, Page: 4, End: 2,
			Box: ob.Box{X: .1, Y: .55 + .04*float64(i), Width: .4, Height: .03}})
	}
	reject(id, in, md)
	regular := historyfixture.Input(src, 5)
	original, _, err := ob.BuildHistoryDraft(id, regular, md)
	if err != nil {
		t.Fatal(err)
	}
	ob.RegisterVerseOmissionForTest(t, id, src.SHA, src.Number)
	reject(id, regular, md)
	if _, err := ob.ValidateDocument(original); err == nil {
		t.Fatal("accepted a verse absent from the source")
	}
	d, plan, err := ob.BuildHistoryDraft(id, in, md)
	if err != nil || len(plan) != 64 {
		t.Fatal("missing historical draft", err)
	}
	if verses := d.Components[0].Cover.WeeklyVerses; verses == nil || len(verses) != 0 {
		t.Fatal("expected an explicit empty array")
	}
	for _, slot := range d.LayoutManifest.Pages[0].FixedSlots {
		if slot.Element == "verseLabel" {
			t.Fatal("unexpected verse heading")
		}
	}
	back := d.LayoutManifest.Pages[len(d.LayoutManifest.Pages)-1]
	headings := map[string]ob.Box{}
	for _, fixed := range back.FixedSlots {
		headings[fixed.Element] = fixed.Box
	}
	news, prayers := headings["announcementsLabel"], headings["prayersLabel"]
	slots := back.Slots
	if len(slots) != 4 || slots[0].Box.Y <= .06 || slots[0].Box.Y+slots[0].Box.Height > news.Y ||
		slots[1].Box.Y < news.Y+news.Height || slots[1].Box.Y >= slots[2].Box.Y ||
		slots[2].Box.Y >= prayers.Y || slots[3].Box.Y < prayers.Y+prayers.Height {
		t.Fatal("back cover text must follow its heading and clear the sidebar")
	}
	submit := in
	submit.DryRun = false
	submit.PlanHash = plan
	if _, next, err := ob.BuildHistoryDraft(id, submit, md); err != nil || next != plan {
		t.Fatal("unstable preview", err)
	}
	d.LayoutManifest.Pages[0].FixedSlots[0].Element = "verseLabel"
	if _, err := ob.ValidateDocument(d); err == nil {
		t.Fatal("accepted a stale heading")
	}
	reject("22222222-2222-4222-8222-222222222222", in, md)
	wrong := in
	wrong.Source.SHA = strings.Repeat("b", 64)
	reject(id, wrong, md)
	wrong = in
	other := md
	other.IssueNumber++
	wrong.Source.Number++
	reject(id, wrong, other)
	cv.WeeklyVerses = nil
	reject(id, in, md)
}

func TestPriorHistoryPlanPreservesCurrentDraft(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	src := ob.HistoryExtractionSource{Number: 1500, Date: "2022-02-20", AssetID: strings.Repeat("c", 32), SHA: strings.Repeat("a", 64)}
	md := ob.CanonicalMetadata{Date: src.Date, IssueNumber: src.Number, Title: "Example"}
	in := historyfixture.Input(src, 5)
	in.Components[4].Items = []ob.Item{{ID: "notice", Blocks: []ob.Block{{ID: "notice-text", Style: ob.ParagraphStyle{FontSize: 12, LineHeight: 16}, Sentences: []ob.Sentence{{ID: "notice-line", Spans: []ob.Span{{Text: "公告", FontRole: "body"}}}}}}}}
	in.Provenance = append(in.Provenance, ob.HistoryOrigin{BlockID: "notice-text", Page: 4, End: 2, Box: ob.Box{X: .1, Y: .5, Width: .4, Height: .03}})
	draft, current, err := ob.BuildHistoryDraft(id, in, md)
	if err != nil {
		t.Fatal(err)
	}
	back := draft.LayoutManifest.Pages[3]
	if len(back.Slots) != 2 || back.Slots[1].Box.Y < .265 || len(draft.Components[0].Cover.WeeklyVerses) != 1 {
		t.Fatal("wrong announcement order or missing verse")
	}
	prior, _, err := ob.BuildHistoryDraft(id, in, md)
	if err != nil {
		t.Fatal(err)
	}
	for i := range prior.LayoutManifest.Pages[3].Slots {
		prior.LayoutManifest.Pages[3].Slots[i].Box = ob.Box{X: .15, Y: .06 + .019*float64(i), Width: .78, Height: .016}
	}
	in.PlanHash, err = ob.HistoryImportChecksum(in, md, prior)
	if err != nil || in.PlanHash == current || ob.MatchesPriorHistoryPlan(in, md, draft) {
		t.Fatal("preview cannot replay a receipt", err)
	}
	in.DryRun = false
	if !ob.MatchesPriorHistoryPlan(in, md, draft) {
		t.Fatal("prior plan not recognized")
	}
	if after, err := ob.HistoryImportChecksum(in, md, draft); err != nil || after != current {
		t.Fatal("replay mutated draft", err)
	}
	in.Provenance[0].Box.X += .01
	if ob.MatchesPriorHistoryPlan(in, md, draft) {
		t.Fatal("accepted different source location")
	}
}
