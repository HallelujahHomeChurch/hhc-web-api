package onlinebulletins

import (
	"math"
	"slices"
	"strings"
)

// Match the entire native row, including the text immediately outside the frame.
// A partial name or another attribution on the same line must still go to review.
func sermonRow(source GeometryDocument, block Block, title, suffix string) bool {
	if len(block.Sentences) != 1 || title == "" {
		return false
	}
	loc := block.Sentences[0].Source
	if loc == nil || loc.Page < 2 || loc.Page >= len(source.Pages) {
		return false
	}
	page := source.Pages[loc.Page-1]
	if page.Number != loc.Page || page.Width <= 0 {
		return false
	}
	lines, err := sourceLines(page, false)
	if err != nil {
		return false
	}
	for _, line := range lines {
		if len(line.parts) == 0 || line.parts[0].Box != loc.Box {
			continue
		}
		inside, outside, ok := framedBodyHeading(line, page.Frames)
		if !ok || len(outside) == 0 {
			return false
		}
		return recognitionSemanticText(lineText(geometryLine{parts: inside})) == title &&
			recognitionSemanticText(lineText(geometryLine{parts: outside})) == suffix
	}
	return false
}

// Restore a paired meeting and Sunday sermon only when both labels and all
// source text agree. Preserve sentence IDs and move their original layout slots.
func RepairSermonBoundary(candidate DocumentCandidate, issues []ReviewIssue) []ReviewIssue {
	d := candidate.Document
	if d == nil || !hashPattern.MatchString(d.SourceAssetChecksum) || d.LayoutManifest.RendererVersion != "v13" || d.SourceAssetChecksum != candidate.Evidence.SourceSHA256 || len(d.Components) < 2 {
		return issues
	}
	c := d.Components[1]
	b := c.BodySection
	if b == nil || c.Type != "bodySection" || b.Kind != "sermon" || len(c.Illustrations) != 0 || len(b.Contributors) != 1 || b.Contributors[0].Role != "speaker" || len(b.Title.Sentences) != 1 {
		return issues
	}
	speaker := &b.Contributors[0].Name
	label := recognitionSemanticText(recognitionBlockText(*speaker))
	if b.Subtitle != nil {
		if label != "牧師" || len(b.Subtitle.Sentences) != 1 {
			return issues
		}
		label += recognitionSemanticText(recognitionBlockText(*b.Subtitle))
	}
	if label != "牧師(福音餐會)" && label != "牧師（福音餐會）" {
		return issues
	}
	title := b.Title.Sentences[0]
	if !sermonRow(candidate.Evidence, b.Title, recognitionSemanticText(recognitionBlockText(b.Title)), "～"+label) || len(speaker.Sentences) != 1 {
		return issues
	}
	sameRow := func(s Sentence) bool {
		return s.Source != nil && s.Source.Page == title.Source.Page && math.Abs(s.Source.Box.Y-title.Source.Box.Y) < .002 && s.Source.Box.X > title.Source.Box.X
	}
	if !sameRow(speaker.Sentences[0]) || b.Subtitle != nil && (!sameRow(b.Subtitle.Sentences[0]) || b.Subtitle.Sentences[0].Source.Box.X <= speaker.Sentences[0].Source.Box.X) {
		return issues
	}
	cut := -1
	for i, block := range b.Blocks {
		value := recognitionSemanticText(recognitionBlockText(block))
		for _, suffix := range []string{"(主日)", "（主日）"} {
			if !strings.HasSuffix(value, suffix) {
				continue
			}
			if cut != -1 || !sermonRow(candidate.Evidence, block, strings.TrimSuffix(value, suffix), suffix) || !block.Sentences[0].Source.FramedTopic {
				return issues
			}
			cut = i
		}
	}
	if cut < 1 || cut >= len(b.Blocks)-1 {
		return issues
	}
	next := Component{ID: templateID("body-", b.Blocks[cut].ID), Type: "bodySection", BodySection: &BodySection{Kind: "sermon", Title: b.Blocks[cut], Blocks: b.Blocks[cut+1:]}}
	next.BodySection.Title.Sentences[0].Source.FramedTopic = false
	moved := map[string]bool{}
	for _, block := range b.Blocks[cut:] {
		moved[block.ID] = true
	}
	b.Blocks = b.Blocks[:cut:cut]
	for _, page := range d.LayoutManifest.Pages {
		for i, slot := range page.Slots {
			if slot.ComponentID != c.ID {
				continue
			}
			if moved[slot.BlockID] {
				page.Slots[i].ComponentID = next.ID
			}
			if b.Subtitle != nil && slot.BlockID == b.Subtitle.ID {
				page.Slots[i].BlockID = speaker.ID
			}
		}
	}
	if b.Subtitle != nil {
		speaker.Sentences = append(speaker.Sentences, b.Subtitle.Sentences...)
		b.Subtitle = nil
	}
	d.Components = slices.Insert(d.Components, 2, next)
	return slices.DeleteFunc(issues, func(x ReviewIssue) bool {
		return x.Code == "ambiguous_body_heading" && x.ComponentID == c.ID && x.BlockID == b.Title.ID && x.SentenceID == title.ID && x.SourcePage == title.Source.Page
	})
}
