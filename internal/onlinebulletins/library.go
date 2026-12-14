package onlinebulletins

import (
	"errors"
	"strings"
)

// ReadingDraft is a transient, issue-scoped view over a validated saved
// revision. It is not a reader response or a new publication contract. Never
// serialize the full text into search, logs or an extraction request.
type ReadingDraft struct {
	IssueID, Locale, SourceChecksum string
	Revision                        int64
	Sections                        []ReadingSection `json:"-"`
}

type ReadingSection struct {
	ID, Type, Kind string
	Paragraphs     []ReadingParagraph `json:"-"`
}
type ReadingParagraph struct {
	ID             string
	ScriptureQuote bool
	Sentences      []ReadingSentence `json:"-"`
}
type ReadingSentence struct {
	ID     string
	Text   string          `json:"-"`
	Source *SourceLocation `json:"-"`
}

// BuildReadingDraft keeps legacy identifiers for annotations. Paper slots
// describe a rendering and cannot prove an original PDF page or reading order.
func BuildReadingDraft(d Document, revision int64) (ReadingDraft, error) {
	if revision <= 0 || d.Series != "general" {
		return ReadingDraft{}, errors.New("invalid reading revision")
	}
	findings, err := ValidateDocument(d)
	if err != nil {
		return ReadingDraft{}, err
	}
	for _, f := range findings {
		if f.Blocking {
			return ReadingDraft{}, errors.New("unresolved reading evidence")
		}
	}
	view := ReadingDraft{IssueID: d.IssueID, Locale: d.ContentLocale, Revision: revision, SourceChecksum: d.SourceAssetChecksum}
	for i := range d.Components {
		c := &d.Components[i]
		section := ReadingSection{ID: c.ID, Type: c.Type}
		if c.BodySection != nil {
			section.Kind = c.BodySection.Kind
		}
		for _, b := range componentBlocks(c) {
			block := ReadingParagraph{ID: b.ID, ScriptureQuote: b.ScriptureQuote}
			for _, sentence := range b.Sentences {
				var text strings.Builder
				for _, span := range sentence.Spans {
					text.WriteString(span.Text)
				}
				ref := ReadingSentence{ID: sentence.ID, Text: text.String()}
				if sentence.Source != nil {
					location := *sentence.Source
					ref.Source = &location
				}
				block.Sentences = append(block.Sentences, ref)
			}
			section.Paragraphs = append(section.Paragraphs, block)
		}
		view.Sections = append(view.Sections, section)
	}
	return view, nil
}

// IndexTarget is a locator, not an entitlement. A consumer must still check
// active publication, exact revision and member access before resolving it.
type IndexTarget struct {
	IssueID, Locale                string
	Revision                       int64
	SectionID, BlockID, SentenceID string
}

// IndexTargets deliberately omits all restricted sections and unknown kinds.
// Song metadata requires a separate licensed catalogue.
func (d ReadingDraft) IndexTargets() []IndexTarget {
	var targets []IndexTarget
	for _, s := range d.Sections {
		switch s.Type {
		case "cover", "backSummary":
		case "bodySection":
			if s.Kind != "sermon" && s.Kind != "teaching" && s.Kind != "reflection" {
				continue
			}
		default:
			continue
		}
		for _, b := range s.Paragraphs {
			for _, sentence := range b.Sentences {
				targets = append(targets, IndexTarget{IssueID: d.IssueID, Locale: d.Locale, Revision: d.Revision, SectionID: s.ID, BlockID: b.ID, SentenceID: sentence.ID})
			}
		}
	}
	return targets
}
