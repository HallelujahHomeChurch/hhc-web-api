package bulletinreader

import (
	"reflect"
	"testing"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

func TestPaperLineSplitKeepsRepeatedTextAnchors(t *testing.T) {
	previous := Snapshot{
		DocumentID: "document-a", Revision: 3, Pages: []string{"page-a"},
		Components: []string{"hymns"}, Sentences: []Anchor{{ID: "a", Text: "再次吟唱再次吟唱", ComponentID: "hymns", PageID: "page-a"}},
		SentenceFragments: map[string][]SourceFragment{"a": {{PageID: "page-a", Start: 0, End: 8}}},
	}
	state := NewState("account-a", previous.DocumentID, previous.Revision)
	for _, mutation := range []Mutation{
		operation("setHighlight", `{"sentenceIds":["a"],"color":"yellow","ranges":[{"sentenceId":"a","start":2,"end":6}]}`),
		operation("createNote", `{"noteId":"28449e78-9938-4b80-811a-dffb6e44ed9e","sentenceIds":["a"],"ranges":[{"sentenceId":"a","start":2,"end":6}],"text":"synthetic note"}`),
		bookmarkOperation("createBookmark", 0, map[string]any{"bookmarkId": bookmarkID, "name": "synthetic bookmark", "sentenceId": "a", "offset": 5, "pageId": "page-a"}),
	} {
		var result Result
		var err error
		state, result, err = Apply("account-a", state, previous, mutation, at)
		if err != nil || result.Status != "applied" {
			t.Fatalf("seed %s: %v (%s)", mutation.Kind, err, result.Status)
		}
	}
	next := previous
	next.Revision++
	next.SentenceFragments = map[string][]SourceFragment{"a": {{PageID: "page-a", Start: 0, End: 4}, {PageID: "page-a", Start: 4, End: 8}}}
	moved, err := MigrateFromSnapshot("account-a", state, previous, next, []onlinebulletins.SentenceMapping{{FromSentenceID: "a", ToSentenceIDs: []string{"a"}, Status: "moved"}}, at)
	if err != nil {
		t.Fatal(err)
	}
	if moved.Notes[0].ReanchorRequired || moved.Notes[0].Quote != state.Notes[0].Quote || !reflect.DeepEqual(moved.Notes[0].Ranges, state.Notes[0].Ranges) {
		t.Fatal("line split changed note range or quoted text")
	}
	if !moved.Highlights[0].Active || !reflect.DeepEqual(moved.Highlights[0].Segments, state.Highlights[0].Segments) {
		t.Fatal("line split changed highlighted range")
	}
	if bookmark := moved.Bookmarks[0]; bookmark.ReanchorRequired || bookmark.Offset != 5 || bookmark.PageID != "page-a" {
		t.Fatal("line split moved the bookmark to the wrong repeated phrase")
	}
}
