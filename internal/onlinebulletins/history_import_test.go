package onlinebulletins_test

import (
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
