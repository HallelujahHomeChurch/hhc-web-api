package onlinebulletins

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestUpdateReusesIdenticalEarlierRoles(t *testing.T) {
	input := updateFixture(t)
	base, local := validDocument(4), validDocument(4)
	semanticMappingRename(&input.Incoming, "sentence-body", "sentence-body", "新稿")
	input.Base, input.Local, input.Published = &base, &local, &local
	client, calls := updateServer(t, []any{readyUpdatePlan(), readyUpdatePlan()}, func(payload map[string]any) {
		text := payload["input"].([]any)[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
		var src map[string]any
		if json.Unmarshal([]byte(strings.TrimPrefix(text, "SOURCE DATA:\n")), &src) != nil || src["Local"] != "Base" || src["Published"] != "Base" || src["Base"] == "Incoming" || !strings.Contains(text, "新稿") {
			t.Error("wrong semantic projection")
		}
	})
	if _, err := client.PlanVerifiedUpdate(t.Context(), input, nil); err != nil || *calls != 2 {
		t.Fatal(err, *calls)
	}
}

func TestRepairScope(t *testing.T) {
	input := updateFixture(t)
	plan := readyUpdatePlan()
	plan.MissingPages = []int{1}
	if validUpdatePlan(input, plan) {
		t.Fatal("ready with missing pages")
	}
	plan.Readiness = "incomplete"
	if !validUpdatePlan(input, plan) {
		t.Fatal("valid source position")
	}
	for _, bad := range [][]int{{0}, {2}, {1, 1}, {41}} {
		plan.MissingPages = bad
		if validUpdatePlan(input, plan) {
			t.Fatal("accepted invalid position")
		}
	}
	plan.MissingPages = []int{16}
	a := []UpdateAttempt{{Plan: plan}, {Plan: plan}}
	a[1].Plan.MissingPages = []int{17}
	j := ExtractionJob{RecheckOf: "previous", RecheckMask: RepairMask(a, 20)}
	for n := 1; n <= 20; n++ {
		if j.needsFreshPage(n) != (n >= 15 && n <= 18) {
			t.Fatal("wrong neighbor scope", n)
		}
	}
	a[1].Plan.MissingPages = nil
	if RepairMask(a, 20) != 0 {
		t.Fatal("missing full fallback")
	}
}

type replayFixture struct {
	recognitionMemoryStore
	previous map[int]PageReplay
}

func (s *replayFixture) LoadPageReplay(_ context.Context, _ ExtractionJob, n int, _ time.Time) (*PageReplay, error) {
	old := s.previous[n]
	return &old, nil
}

func TestReplayReassemblesRevalidatedPagesAcrossPDFs(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	snapshot := ConversionTemplateSettings()
	job := ExtractionJob{ID: "new", Canonical: candidateIssue(), SourceAssetChecksum: source.SourceSHA256, TemplateSnapshot: &snapshot, ExtractorVersion: RecognitionExtractorVersion()}
	store := &replayFixture{recognitionMemoryStore: recognitionMemoryStore{pages: map[int]RecognitionCheckpoint{}}, previous: map[int]PageReplay{}}
	var cont *RecognitionContinuation
	for i, p := range pages {
		p.Canonical = &job.Canonical.Metadata
		p.Continuation = cont
		p.SourceSHA256 = strings.Repeat("9", 64)
		r := results[i]
		r.SemanticSHA256, _ = recognitionSemanticSHA256(p, r)
		proof, err := VerifiedRecognitionProgress(p, r)
		if err != nil {
			t.Fatal(err)
		}
		store.previous[p.Page] = PageReplay{"old", p.SourceSHA256, proof, r, RecognitionUsage{Model: RecognitionDeployment, Requests: 2}}
		cont, err = NextRecognitionContinuation(p, r)
		if err != nil {
			t.Fatal(err)
		}
	}
	runner := RecognitionRunner{Client: &AzureExtractor{deployment: RecognitionDeployment}, Store: store, Assets: validDocument(4).LayoutManifest.Assets}
	candidate, issues, err := runner.Run(t.Context(), job, source, pages, nil)
	if err != nil || candidate.Document == nil || len(issues) > 0 || len(store.pages) != 4 {
		t.Fatal("reassembly", issues, err)
	}
	for n, c := range store.pages {
		if c.ReusedFrom != "old" || c.Usage.Requests != 0 || c.InputSHA256 == store.previous[n].Proof.InputSHA256 {
			t.Fatal("provenance", n)
		}
	}
	p := pages[0]
	p.Canonical = &job.Canonical.Metadata
	key := store.pages[1]
	if _, ok := store.previous[1].bind(p, key); !ok {
		t.Fatal("expected match")
	}
	for _, mutate := range []func(*RecognitionPage){
		func(p *RecognitionPage) { p.PNG = append(append([]byte{}, p.PNG...), 0) },
		func(p *RecognitionPage) { p.CompletenessRecheck = true },
		func(p *RecognitionPage) { p.TotalPages++ },
		func(p *RecognitionPage) { p.Width++ },
	} {
		bad := p
		mutate(&bad)
		if _, ok := store.previous[1].bind(bad, key); ok {
			t.Fatal("accepted changed input")
		}
	}
}
