package onlinebulletins

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReadingDraftPreservesOrderAndSeparatesRestrictedContent(t *testing.T) {
	d := validDocument(12)
	draft, err := BuildReadingDraft(d, 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(draft.Sections) != 6 || draft.Sections[1].Kind != "sermon" || draft.Sections[5].ID != "prayers" || len(draft.Sections[5].Paragraphs) != 1 {
		t.Fatal("lost section")
	}
	var ids []string
	for _, sec := range draft.Sections {
		for _, block := range sec.Paragraphs {
			for _, s := range block.Sentences {
				ids = append(ids, s.ID)
			}
		}
	}
	anchors := ReaderAnchors(d, CanonicalMetadata{})
	if len(ids) != len(anchors) {
		t.Fatal("lost anchor")
	}
	for i, a := range anchors {
		if ids[i] != a.ID {
			t.Fatal("reordered sentence")
		}
	}
	body := draft.Sections[1].Paragraphs[2].Sentences[0]
	if body.ID != "sentence-body" || body.Source != nil || body.Text != "正文。" {
		t.Fatal("rendered page confused with source")
	}
	targets := draft.IndexTargets()
	encoded, _ := json.Marshal(targets)
	for _, forbidden := range []string{"prayer", "announcement", "lyric", "正文", "代求", "歌詞"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatal("restricted or copied text")
		}
	}
	if !strings.Contains(string(encoded), "sentence-body") {
		t.Fatal("missing body target")
	}
	d.Components[1].BodySection.Kind = "testimony"
	v, err := BuildReadingDraft(d, 8)
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range v.IndexTargets() {
		if target.SectionID == "body" {
			t.Fatal("testimony indexed without separate approval")
		}
	}
}
func TestReadingDraftRejectsMissingIdentity(t *testing.T) {
	d := validDocument(12)
	if _, err := BuildReadingDraft(d, 0); err == nil {
		t.Fatal("missing revision")
	}
	d.Components[1].ID = d.Components[0].ID
	if _, err := BuildReadingDraft(d, 1); err == nil {
		t.Fatal("malformed document")
	}
}
