package inventory

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func source(n int, name, digest string) Source {
	return Source{Number: n, Name: name, SHA256: strings.Repeat(digest, 64), Kind: "complete", Locale: "zh-Hant", Series: "general"}
}
func only(t *testing.T, s []Source, c []Edition) Row {
	t.Helper()
	got, err := Plan(s, c)
	if err != nil || len(got) != 1 {
		t.Fatalf("plan: %v %v", got, err)
	}
	return got[0]
}
func TestCompleteUpdateWinsRegardlessOfOrder(t *testing.T) {
	for _, name := range []string{"更新1234期-標題.pdf", "更新版1234期.pdf", "更新繁體1234期.pdf", "更新版-繁體1234期.pdf", "1234期-主題（更新版）.PDF", "更新 １２３４ 期.pdf", "更新-1234期.pdf"} {
		s := []Source{source(1234, "1234期-生命更新.pdf", "a"), source(1234, name, "b"), source(1234, "1234期-主題.pdf", "a")}
		one := only(t, s, nil)
		slices.Reverse(s)
		if one != only(t, s, nil) || one.SHA256 != strings.Repeat("b", 64) || !one.Updated || one.Action != "missing" {
			t.Errorf("%s: %+v", name, one)
		}
		b, _ := json.Marshal(one)
		if strings.Contains(string(b), "pdf") || strings.Contains(string(b), "標題") {
			t.Fatal("disclosed file name")
		}
	}
}
func TestNoFallbackForDamagedOrAmbiguousUpdate(t *testing.T) {
	base := source(1234, "1234期-得更新.pdf", "a")
	x := source(1234, "更新1234期.pdf", "b")
	y := source(1234, "1234期（更新版）.pdf", "c")
	if r := only(t, []Source{base, x, y}, nil); r.Action != "conflict" || r.SHA256 != "" {
		t.Fatal(r)
	}
	x.Kind = "damaged"
	if r := only(t, []Source{base, x}, nil); r.Action != "check-source" {
		t.Fatal(r)
	}
	x.Kind = "part"
	if r := only(t, []Source{base, x}, nil); r.Updated || r.SHA256 != base.SHA256 {
		t.Fatal(r)
	}
	x.Kind = "complete"
	x.Name = "更新2-1234期.pdf"
	if r := only(t, []Source{base, x, y}, nil); r.SHA256 != x.SHA256 {
		t.Fatal(r)
	}
}
func TestCoverageAndOwnership(t *testing.T) {
	base := source(1234, "1234-繁體.pdf", "a")
	copy := base
	copy.Number = 1233
	copy.Name = "1233期.pdf"
	c := Edition{Number: 1234, Aliases: []int{1233}, Status: "published", PDF: true, SHA256: base.SHA256}
	for _, test := range []struct {
		mutate func(*Edition)
		want   string
	}{
		{func(e *Edition) {}, "add-reading"},
		{func(e *Edition) { e.Traditional = true }, "derive"},
		{func(e *Edition) { e.Traditional = true; e.Simplified = true }, "migrate"},
		{func(e *Edition) { e.Status = "unpublished" }, "withdrawn"},
		{func(e *Edition) { e.Draft = true }, "draft"},
		{func(e *Edition) { e.SHA256 = strings.Repeat("b", 64) }, "compare"},
	} {
		row := c
		test.mutate(&row)
		if r := only(t, []Source{base, copy}, []Edition{row}); r.Action != test.want || r.Number != 1234 {
			t.Fatal(r)
		}
	}
	children := base
	children.Series = "children"
	other := base
	other.Locale = "zh-Hans"
	if rows, err := Plan([]Source{children, other}, nil); err != nil || len(rows) != 0 {
		t.Fatalf("excluded: %v %v", rows, err)
	}
	if _, err := Plan(nil, []Edition{c, {Number: 1233, Status: "draft"}}); err == nil {
		t.Fatal("duplicate alias")
	}
}
func TestDatedUpdatesAndConflicts(t *testing.T) {
	a := source(1234, "更新1234期.pdf", "a")
	b := source(1234, "更新1234期.pdf", "b")
	a.RevisionDate = "2025-04-01"
	b.RevisionDate = "2025-04-02"
	if r := only(t, []Source{b, a}, nil); r.SHA256 != b.SHA256 {
		t.Fatal(r)
	}
	a.RevisionDate = "2025-04-32"
	if _, err := Plan([]Source{a}, nil); err == nil {
		t.Fatal("invalid date")
	}
	b.Name = "更新1235期-同名.pdf"
	if r := only(t, []Source{b}, nil); r.Action != "check-source" {
		t.Fatal(r)
	}
}
func TestNoDuplicateUploadWhenSameDigestAcrossIssues(t *testing.T) {
	a := source(1234, "1234期.pdf", "a")
	b := source(1235, "1235期.pdf", "a")
	rows, err := Plan([]Source{a, b}, nil)
	if err != nil || len(rows) != 2 || rows[0].Number != 1235 || rows[0].Action != "conflict" || rows[1].Action != "conflict" {
		t.Fatal(rows, err)
	}
}
func TestCorrectionsOutrankUncertainOriginal(t *testing.T) {
	base := source(1234, "1234期.pdf", "a")
	base.Kind = "uncertain"
	for _, name := range []string{"更正繁體1234期.pdf", "最新更正版--1234期.pdf", "更正1234期.pdf"} {
		update := source(1234, name, "d")
		for _, s := range [][]Source{{base, update}, {update, base}} {
			if r := only(t, s, nil); r.SHA256 != update.SHA256 || !r.Updated {
				t.Fatal(r)
			}
		}
	}
}
func TestLatestPrefixAndDistractors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		want    string
		updated bool
	}{
		{"最新1234期-生命.pdf", "missing", true},
		{"2017.03.19-1234期-標題.pdf", "missing", false},
		{"2017.03.19-1235-標題.pdf", "check-source", false},
		{"1234期-每日更新.pdf", "missing", false},
		{"1235期-標題（更新版）.pdf", "check-source", false},
		{"最新1234期-生命.docx", "check-source", false},
		{"1235-繁體.pdf", "check-source", false},
	} {
		if r := only(t, []Source{source(1234, tc.name, "a")}, nil); r.Action != tc.want || r.Updated != tc.updated {
			t.Error(tc.name, r)
		}
	}
}
func TestAmbiguousNumberAndRevisionMarkers(t *testing.T) {
	for _, name := range []string{"1239繁體.pdf", "1239生命的題目.pdf", "更新2-1238期（更新版3）.pdf"} {
		if r := only(t, []Source{source(1238, name, "a")}, nil); r.Action != "check-source" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	a := source(1238, "更新2-1238期.pdf", "a")
	b := source(1238, "更新1238期（更新版3）.pdf", "b")
	if r := only(t, []Source{a, b}, nil); r.SHA256 != b.SHA256 {
		t.Error("ignored suffix", r)
	}
	a.RevisionDate = "2026-01-02"
	b.RevisionDate = "2026-01-01"
	for _, s := range [][]Source{{a, b}, {b, a}} {
		if r := only(t, s, nil); r.Action != "conflict" {
			t.Error("date contradicts sequence", r)
		}
	}
}
