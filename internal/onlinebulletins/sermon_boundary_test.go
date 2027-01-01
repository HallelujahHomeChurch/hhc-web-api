package onlinebulletins

import (
	"strings"
	"testing"
)

func TestPairedSermonBoundary(t *testing.T) {
	for _, tc := range []string{"paired", "extra speaker", "unframed", "duplicate", "different source"} {
		t.Run(tc, func(t *testing.T) {
			box := func(x, y, w float64) Box { return Box{X: x, Y: y, Width: w, Height: .02} }
			text := func(x, y, w float64, s string) GeometryText {
				return GeometryText{Box: box(x, y, w), FontSize: 12, Text: s}
			}
			block := func(id string, run GeometryText) Block {
				return Block{ID: id, Sentences: []Sentence{{ID: "s" + id, Spans: []Span{{Text: run.Text}}, Source: &SourceLocation{Page: 2, Box: run.Box}}}}
			}
			parts := []GeometryText{text(.1, .2, .2, "第一篇"), text(.3, .2, .03, "～"), text(.33, .2, .05, "牧師"), text(.38, .2, .15, "(福音餐會)"), text(.1, .6, .2, "另一篇"), text(.3, .6, .1, "(主日)")}
			sunday := block("next", parts[4])
			sunday.Sentences[0].Spans[0].Text += "(主日)"
			sunday.Sentences[0].Source.FramedTopic = true
			tag := block("label", parts[3])
			body := &BodySection{Kind: "sermon", Title: block("title", parts[0]), Subtitle: &tag, Contributors: []Contributor{{Role: "speaker", Name: block("speaker", parts[2])}}, Blocks: []Block{{ID: "one"}, sunday, {ID: "two"}}}
			hash := strings.Repeat("a", 64)
			doc := &Document{SourceAssetChecksum: hash, Components: []Component{{}, {ID: "first", Type: "bodySection", BodySection: body}}}
			doc.LayoutManifest.RendererVersion = "v13"
			slots := []Slot{{ComponentID: "first", BlockID: "label"}, {ComponentID: "first", BlockID: "two"}}
			doc.LayoutManifest.Pages = []LayoutPage{{}, {Slots: slots}}
			page := GeometryPage{Number: 2, Width: 600, Height: 800, Texts: parts, Frames: []GeometryFrame{{Element: "bodyHeadingFrame", Box: parts[0].Box}, {Element: "bodyHeadingFrame", Box: parts[4].Box}}}
			switch tc {
			case "extra speaker":
				page.Texts = append(parts, text(.54, .2, .1, "另名"))
			case "unframed":
				page.Frames = page.Frames[:1]
			case "duplicate":
				body.Blocks = append(body.Blocks, sunday, Block{ID: "third"})
			case "different source":
				hash = strings.Repeat("b", 64)
			}
			c := DocumentCandidate{Document: doc, Evidence: GeometryDocument{SourceSHA256: hash, Pages: []GeometryPage{{}, page, {}}}}
			issues := RepairSermonBoundary(c, []ReviewIssue{{Code: "ambiguous_body_heading", ComponentID: "first", BlockID: "title", SentenceID: "stitle", SourcePage: 2}, {Code: "unknown_font_role"}})
			if tc != "paired" {
				if len(issues) != 2 || len(doc.Components) != 2 || body.Subtitle == nil {
					t.Fatal("unproven boundary accepted")
				}
				return
			}
			if len(issues) != 1 || issues[0].Code != "unknown_font_role" || len(doc.Components) != 3 || len(body.Blocks) != 1 || body.Subtitle != nil || recognitionBlockText(body.Contributors[0].Name) != "牧師(福音餐會)" || slots[0].BlockID != "speaker" || slots[1].ComponentID != doc.Components[2].ID || doc.Components[2].BodySection.Title.ID != "next" {
				t.Fatal("lost or merged article", issues)
			}
		})
	}
}
