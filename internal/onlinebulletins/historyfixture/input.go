// Package historyfixture supplies synthetic, non-member data for contract tests.
package historyfixture

import (
	"fmt"
	ob "github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

func Input(src ob.HistoryExtractionSource, version int64) ob.HistoryDraftInput {
	in := ob.HistoryDraftInput{Source: src, CanonicalVersion: version, DryRun: true}
	for i := 0; i < 4; i++ {
		in.Pages = append(in.Pages, ob.HistoryPage{Width: 595, Height: 842})
	}
	block := func(pg int) ob.Block {
		id := fmt.Sprintf("block-%d", len(in.Provenance))
		in.Provenance = append(in.Provenance, ob.HistoryOrigin{BlockID: id, Page: pg, Box: ob.Box{X: .1, Y: .1 + .04*float64(len(in.Provenance)), Width: .4, Height: .03}, End: 2})
		return ob.Block{ID: id, Style: ob.ParagraphStyle{FontSize: 12, LineHeight: 16}, Sentences: []ob.Sentence{{ID: id + "-sentence", Spans: []ob.Span{{Text: "例文", FontRole: "body"}}}}}
	}
	item := func(id string) []ob.Item { return []ob.Item{{ID: id, Blocks: []ob.Block{block(1)}}} }
	cover := ob.Cover{Welcome: []ob.Block{block(1)}, Worship: item("worship"), Work: item("work"), WordQuestions: item("word"), WeeklyVerses: []ob.Block{block(1)}}
	body := ob.BodySection{Kind: "sermon", Title: block(2), Blocks: []ob.Block{block(2)}}
	song := ob.Hymn{ID: "song", Title: block(3), Sections: []ob.HymnSection{{ID: "verse", Kind: "verse", Lines: []ob.Block{block(3)}}}}
	in.Components = []ob.Component{
		{ID: "cover", Type: "cover", Cover: &cover},
		{ID: "body", Type: "bodySection", BodySection: &body},
		{ID: "hymns", Type: "hymnLyrics", HymnLyrics: &ob.HymnLyrics{Hymns: []ob.Hymn{song}}},
		{ID: "summary", Type: "backSummary", Items: []ob.Item{{ID: "summary-item", Blocks: []ob.Block{block(4)}}}},
		{ID: "news", Type: "announcements", Items: []ob.Item{}},
		{ID: "prayers", Type: "victoriesAndPrayers", Items: []ob.Item{}},
	}
	return in
}
