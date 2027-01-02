package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

type fixtureInference struct {
	ids       []string
	revision  string
	canonical bool
	mismatch  bool
}

func (f *fixtureInference) Infer(_ context.Context, id string, input airesponses.Input, _ int64) (airesponses.Inference, error) {
	if id == "" {
		return airesponses.Inference{}, errEvaluation
	}
	for _, prev := range f.ids {
		if id == prev {
			return airesponses.Inference{}, errEvaluation
		}
	}
	f.ids = append(f.ids, id)
	if f.canonical && !strings.Contains(input.Text, "PRIVATE_TITLE") {
		return airesponses.Inference{}, errEvaluation
	}
	role, group := "body_paragraph", "article-1"
	if f.canonical {
		role, group = "cover_verse", "verse"
	}
	if f.mismatch && len(f.ids) > 1 {
		role, group = "cover_verse", "verse"
	}
	result, _ := json.Marshal(onlinebulletins.RecognitionResult{Page: 1, Blocks: []onlinebulletins.RecognitionBlock{{Mode: "native", Role: role, Group: group, SourceIDs: []string{"p1-t1"}, Box: onlinebulletins.Box{X: .2, Y: .3, Width: .5, Height: .02}}}, UnassignedIDs: []string{}})
	return airesponses.Inference{V: 1, Output: string(result), Receipts: []airesponses.Receipt{{RequestID: id, Revision: f.revision, Outcome: "succeeded", Usage: &airesponses.Usage{InputTokens: 100, OutputTokens: 40}}}}, nil
}
func (f *fixtureInference) newEvaluator(func(string) string) (*onlinebulletins.Extractor, error) {
	return onlinebulletins.NewExtractor(f)
}
func env(k string) string {
	switch k {
	case "HHC_AI_EVALUATION_TOKEN":
		return strings.Repeat("a", 64)
	case "HHC_AI_EVALUATION_REVISION":
		return "candidate"
	}
	return ""
}
func testPages(t *testing.T) []onlinebulletins.RecognitionPage {
	t.Helper()
	var pixels bytes.Buffer
	if err := png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return []onlinebulletins.RecognitionPage{{SourceSHA256: strings.Repeat("a", 64), Page: 1, TotalPages: 1, Width: 612, Height: 792, PNG: pixels.Bytes(), Native: []onlinebulletins.RecognitionText{{ID: "p1-t1", Text: "PRIVATE_SOURCE_SENTINEL", Box: onlinebulletins.Box{X: .2, Y: .3, Width: .5, Height: .02}}}}}
}

func writeBundle(t *testing.T, path string, pages []onlinebulletins.RecognitionPage) {
	t.Helper()
	data, err := json.Marshal(evaluationBundle{Version: 1, Pages: pages})
	if err != nil || os.WriteFile(path, data, 0600) != nil {
		t.Fatal("write fixture")
	}
}

func TestEvaluationWritesPrivateResultsAndContentFreeUsage(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, "source.json")
	writeBundle(t, bundle, testPages(t))
	fixture := &fixtureInference{revision: "candidate"}
	var output bytes.Buffer
	dir := filepath.Join(root, "results")
	if err := runWithEvaluator(context.Background(), []string{"run", "--bundle", bundle, "--output", dir, "--repeat", "2"}, &output, env, nil, fixture.newEvaluator); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), "PRIVATE_") {
		t.Fatal("private data reached stdout")
	}
	metrics, err := os.ReadFile(filepath.Join(dir, "metrics.json"))
	if err != nil || strings.Contains(string(metrics), "PRIVATE_") {
		t.Fatal("missing or unsafe metrics", err)
	}
	var report evaluationReport
	if json.Unmarshal(metrics, &report) != nil || report.Requests != 2 || report.Passed != 2 || report.InputTokens != 200 || report.OutputTokens != 80 {
		t.Fatal("incomplete evaluation accounting", string(metrics))
	}
	files, _ := os.ReadDir(dir)
	if len(files) != 3 {
		t.Fatal("expected private results and metrics", len(files))
	}
	for _, file := range files {
		info, _ := file.Info()
		if info.Mode().Perm() != 0600 {
			t.Fatal("result permissions", info.Mode())
		}
	}
	if info, _ := os.Stat(dir); info.Mode().Perm() != 0700 {
		t.Fatal("directory permissions", info.Mode())
	}
	if err := runWithEvaluator(context.Background(), []string{"run", "--bundle", bundle, "--output", dir}, io.Discard, env, nil, fixture.newEvaluator); err == nil {
		t.Fatal("existing evaluation overwritten")
	}
}

func TestPrepareEvaluationBundleDoesNotNeedProviderCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bundle.json")
	var output bytes.Buffer
	prepare := func(context.Context, string) ([]onlinebulletins.RecognitionPage, error) { return testPages(t), nil }
	if err := run(context.Background(), []string{"prepare", "--source", "private.pdf", "--bundle", path}, &output, func(string) string { t.Error("prepare read credentials"); return "" }, prepare); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), "PRIVATE_") {
		t.Fatal("private source printed")
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("bundle permissions", err)
	}
	if err := run(context.Background(), []string{"prepare", "--source", "private.pdf", "--bundle", path}, io.Discard, func(string) string { return "" }, prepare); err == nil {
		t.Fatal("bundle overwritten")
	}
}

func TestEvaluationRejectsInvalidArgumentsWithoutProviderAccess(t *testing.T) {
	for _, args := range [][]string{{}, {"run", "--repeat", "3"}, {"run", "--repeat", "0"}, {"prepare"}, {"run", "--bundle", "missing"}, {"unknown"}} {
		if err := run(context.Background(), args, io.Discard, func(string) string { return "" }, nil); err == nil {
			t.Fatal("invalid input accepted", args)
		}
	}
}

func TestVerifiedEvaluationIncludesCanonicalContextAndAllCalls(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, "bundle.json")
	writeBundle(t, bundle, testPages(t))
	canonical := filepath.Join(root, "canonical.json")
	if err := os.WriteFile(canonical, []byte(`{"title":"PRIVATE_TITLE","subtitle":"","issueNumber":1746,"date":"2026-11-08"}`), 0600); err != nil {
		t.Fatal(err)
	}
	fixture := &fixtureInference{revision: "candidate", canonical: true}
	var out bytes.Buffer
	if err := runWithEvaluator(context.Background(), []string{"run", "--bundle", bundle, "--canonical", canonical, "--verify", "--output", filepath.Join(root, "results")}, &out, env, nil, fixture.newEvaluator); err != nil {
		t.Fatal(err)
	}
	var report evaluationReport
	if json.Unmarshal(out.Bytes(), &report) != nil || report.Pages != 1 || report.Requests != 2 || len(fixture.ids) != 2 || report.InputTokens != 200 || strings.Contains(out.String(), "PRIVATE_") {
		t.Fatal("verification accounting/context unsafe", out.String(), len(fixture.ids))
	}
}

func TestNoLegacyProviderFallback(t *testing.T) {
	if _, err := onlinebulletins.NewPrivateEvaluator(func(k string) string {
		if strings.HasPrefix(k, "AZURE_") {
			return "configured"
		}
		return ""
	}); err == nil {
		t.Fatal("accepted missing private evaluation binding")
	}
}

func TestPrivateEvaluationRejectsMixedCredentials(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, "bundle.json")
	writeBundle(t, bundle, testPages(t))
	for _, key := range []string{"AZURE_OPENAI_API_KEY", "CMS_OPENAI_API_KEY", "HHC_AI_RECOGNITION_TOKEN", "HHC_AI_TRANSLATION_EVAL_TOKEN", "HHC_AI_SUMMARY_TOKEN", "HHC_AI_EVALUATION_REVISION", "HHC_AI_EVALUATION_TOKEN"} {
		t.Run(key, func(t *testing.T) {
			f := &fixtureInference{revision: "candidate"}
			err := runWithEvaluator(context.Background(), []string{"run", "--bundle", bundle, "--output", filepath.Join(root, key)}, io.Discard, func(k string) string {
				if k == key {
					if env(key) != "" {
						return ""
					}
					return "configured"
				}
				return env(k)
			}, nil, f.newEvaluator)
			if err == nil || len(f.ids) != 0 {
				t.Fatal("accepted missing or mixed evaluation credential")
			}
		})
	}
}
func TestRejectWrongRevisionBeforeRepeatAndPreserveFailure(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, "bundle.json")
	writeBundle(t, bundle, testPages(t))
	f := &fixtureInference{revision: "other"}
	out := filepath.Join(root, "results")
	err := runWithEvaluator(context.Background(), []string{"run", "--bundle", bundle, "--repeat", "2", "--output", out}, io.Discard, env, nil, f.newEvaluator)
	if err == nil || len(f.ids) != 1 {
		t.Fatal("revision mismatch was retried or accepted")
	}
	data, err := os.ReadFile(filepath.Join(out, "page-01-run-1.json"))
	var row evaluationResult
	if err != nil || json.Unmarshal(data, &row) != nil || row.JobID == "" || row.Valid || row.Failure != "unverified_revision" || len(row.Proposal.Blocks) != 0 {
		t.Fatal("invalid failure checkpoint")
	}
}

func TestEvaluationKeepsSeparateDisagreementAndReviewCheckpoints(t *testing.T) {
	root := t.TempDir()
	bundle := filepath.Join(root, "bundle.json")
	writeBundle(t, bundle, testPages(t))
	f := &fixtureInference{revision: "candidate", mismatch: true}
	out := filepath.Join(root, "results")
	err := runWithEvaluator(context.Background(), []string{"run", "--bundle", bundle, "--verify", "--output", out}, io.Discard, env, nil, f.newEvaluator)
	if err != nil || len(f.ids) != 4 {
		t.Fatalf("expected independent disagreement, repair and final review, got %d %v", len(f.ids), err)
	}
	for _, step := range []struct {
		number string
		role   string
		failed bool
	}{{"1", "body_paragraph", false}, {"2", "cover_verse", true}, {"3", "cover_verse", false}, {"4", "cover_verse", false}} {
		data, err := os.ReadFile(filepath.Join(out, "page-01-run-1-attempt-"+step.number+".json"))
		var row onlinebulletins.RecognitionCheckpoint
		if err != nil || json.Unmarshal(data, &row) != nil || row.InputSHA256 == "" || row.ProtocolSHA256 == "" || row.ModelVersion != "candidate" || len(row.Result.Blocks) != 1 || row.Result.Blocks[0].Role != step.role || (row.ErrorCode != "") != step.failed {
			t.Errorf("missing or incorrect evaluation checkpoint %s", step.number)
		}
	}
}
