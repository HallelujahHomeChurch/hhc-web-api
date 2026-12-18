package onlinebulletins

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

// HistoryExtractorDraft pins the untouched result of the first extraction.
// The repository verifies all pins against the locked private document.
type HistoryExtractorDraft struct {
	DocumentID      string `json:"documentId"`
	Version         int64  `json:"version"`
	BaseRevision    int64  `json:"baseRevision"`
	LocalRevision   int64  `json:"localRevision"`
	ExtractionJobID string `json:"extractionJobId"`
	LayoutJobID     string `json:"layoutJobId"`
}

func (d HistoryExtractorDraft) Valid() bool {
	if d.Version < 2 || d.Version == math.MaxInt64 || d.BaseRevision != 1 ||
		d.LocalRevision <= d.BaseRevision || d.LocalRevision == math.MaxInt64 {
		return false
	}
	for _, raw := range []string{d.DocumentID, d.ExtractionJobID, d.LayoutJobID} {
		id, err := uuid.Parse(raw)
		if err != nil || id == uuid.Nil || id.String() != raw {
			return false
		}
	}
	return d.DocumentID != d.ExtractionJobID && d.DocumentID != d.LayoutJobID && d.ExtractionJobID != d.LayoutJobID
}

type HistoryDraftInput struct {
	CanonicalVersion int64                   `json:"canonicalVersion"`
	Source           HistoryExtractionSource `json:"historySource"`
	DryRun           bool                    `json:"dryRun"`
	PlanHash         string                  `json:"planHash,omitempty"`
	FailedJobID      string                  `json:"historyFailedJobId,omitempty"`
	ExtractorDraft   *HistoryExtractorDraft  `json:"historyExtractorDraft,omitempty"`
	Pages            []HistoryPage           `json:"pages"`
	Components       []Component             `json:"components"`
	Provenance       []HistoryOrigin         `json:"provenance"`
}
type HistoryPage struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}
type HistoryOrigin struct {
	BlockID string `json:"blockId"`
	Page    int    `json:"page"`
	Box     Box    `json:"box"`
	Start   int    `json:"start"`
	End     int    `json:"end"`
	Column  int    `json:"column"`
}
type HistoryDraftResult struct {
	DryRun      bool   `json:"dryRun"`
	PlanHash    string `json:"planHash"`
	DocumentID  string `json:"documentId,omitempty"`
	Revision    int64  `json:"revision,omitempty"`
	LayoutJobID string `json:"layoutJobId,omitempty"`
	Version     int64  `json:"version,omitempty"`
	Replay      bool   `json:"replay"`
}

// ExpectedVersion is the original online If-Match, including on replay.
func (in HistoryDraftInput) ExpectedVersion() int64 {
	if in.ExtractorDraft != nil {
		return in.ExtractorDraft.Version
	}
	if in.FailedJobID != "" {
		return 1
	}
	return 0
}

func (in HistoryDraftInput) Valid() bool {
	if in.ExtractorDraft != nil && (in.FailedJobID != "" || !in.ExtractorDraft.Valid()) {
		return false
	}
	return in.CanonicalVersion > 0 && in.Source.Valid() && (in.FailedJobID == "" || uuid.Validate(in.FailedJobID) == nil) &&
		((in.DryRun && in.PlanHash == "") || (!in.DryRun && hashPattern.MatchString(in.PlanHash))) &&
		len(in.Pages) >= 4 && len(in.Pages) <= 40 && len(in.Components) >= 6 && len(in.Components) <= 256 && len(in.Provenance) > 0 && len(in.Provenance) <= 50000
}

// The API has no renderer filesystem. Pin the same manifest as the extractor.
//
//go:embed history_assets.json
var historyAssets []byte

func BuildHistoryDraft(issueID string, in HistoryDraftInput, canonical CanonicalMetadata) (Document, string, error) {
	fail := func() (Document, string, error) { return Document{}, "", ErrComponentEdit }
	if !in.Valid() || uuid.Validate(issueID) != nil || canonical.IssueNumber != in.Source.Number || canonical.Date != in.Source.Date {
		return fail()
	}
	assets, err := decodeBundledTemplateAssets(historyAssets, "983f2545fd63ad9afe04c9cde5c3456c76934d2aa08a81050595e8f909f6120f")
	if err != nil {
		return fail()
	}
	snapshot := ConversionTemplateSettings()
	d := Document{IssueID: issueID, Series: "general", ContentLocale: "zh-Hant", TemplateVersion: "v1", SchemaVersion: "1", SourcePageCount: len(in.Pages), SourceAssetChecksum: in.Source.SHA, TemplateSnapshot: &snapshot, LayoutManifest: LayoutManifest{TemplateVersion: "v1", RendererVersion: "v13", RendererArtifactSha256: RendererV13SHA256, Assets: assets}}
	for i, p := range in.Pages {
		if !finite(p.Width) || !finite(p.Height) || p.Width < 72 || p.Height < 72 {
			return fail()
		}
		id := fmt.Sprintf("page-%d", i+1)
		d.Pages = append(d.Pages, Page{ID: id, Width: p.Width, Height: p.Height})
		d.LayoutManifest.Pages = append(d.LayoutManifest.Pages, LayoutPage{PageID: id, Slots: []Slot{}})
	}
	raw, err := json.Marshal(in.Components)
	if err != nil || json.Unmarshal(raw, &d.Components) != nil {
		return fail()
	}
	if err = prepareHistoryBlocks(&d, in.Provenance, canonical); err != nil {
		return fail()
	}
	if _, err = ValidateDocument(d); err != nil {
		return Document{}, "", err
	}
	digest, err := HistoryImportChecksum(in, canonical, d)
	if err != nil {
		return fail()
	}
	return d, digest, nil
}

// HistoryImportChecksum is also used to verify the stored immutable draft
// and source ranges without rebuilding it with newer presentation defaults.
func HistoryImportChecksum(in HistoryDraftInput, canonical CanonicalMetadata, d Document) (string, error) {
	plan, err := json.Marshal(struct {
		Version        int64
		Source         HistoryExtractionSource
		FailedJob      string
		Metadata       CanonicalMetadata
		Draft          Document
		Locations      []HistoryOrigin
		ExtractorDraft *HistoryExtractorDraft `json:"historyExtractorDraft,omitempty"`
	}{in.CanonicalVersion, in.Source, in.FailedJobID, canonical, d, in.Provenance, in.ExtractorDraft})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(plan)
	return hex.EncodeToString(hash[:]), nil
}

// MatchesPriorHistoryPlan checks an older submission against the current
// validated draft with only its original back-page positions restored.
// This can identify a receipt for replay, never authorize a new import.
func MatchesPriorHistoryPlan(in HistoryDraftInput, canonical CanonicalMetadata, draft Document) bool {
	if in.DryRun || originalCoverWithoutVerse(draft) != 0 || len(draft.LayoutManifest.Pages) == 0 {
		return false
	}
	draft.LayoutManifest.Pages = slices.Clone(draft.LayoutManifest.Pages)
	back := &draft.LayoutManifest.Pages[len(draft.LayoutManifest.Pages)-1]
	back.Slots = slices.Clone(back.Slots)
	// Explicit float64 products here and in the draft builder prevent fused
	// multiply-add from changing serialized coordinates across architectures.
	for i := range back.Slots {
		back.Slots[i].Box = Box{X: .15, Y: .06 + float64(.019*float64(i)), Width: .78, Height: .016}
	}
	hash, err := HistoryImportChecksum(in, canonical, draft)
	return err == nil && hash == in.PlanHash
}

// Only source ranges enter the import boundary. The server owns all slots,
// presentation geometry, template values and the subsequent layout proof.
func prepareHistoryBlocks(d *Document, locations []HistoryOrigin, meta CanonicalMetadata) error {
	n := len(d.Pages)
	origins := map[string][]HistoryOrigin{}
	for _, o := range locations {
		if o.Page < 1 || o.Page > n || o.Start < 0 || o.End <= o.Start || !validBox(o.Box) || o.Column < 0 || o.Column > 2 {
			return ErrComponentEdit
		}
		origins[o.BlockID] = append(origins[o.BlockID], o)
	}
	recognitionFixedSlots(d, meta, GeometryPage{})
	number := originalCoverWithoutVerse(*d)
	if number != 0 {
		cover := d.Components[0].Cover
		if number != meta.IssueNumber || cover == nil || cover.WeeklyVerses == nil || len(cover.WeeklyVerses) != 0 {
			return ErrComponentEdit
		}
		first := &d.LayoutManifest.Pages[0]
		first.FixedSlots = slices.DeleteFunc(first.FixedSlots, func(s FixedSlot) bool { return s.Element == "verseLabel" })
	}
	hymnY := 1.0
	slots := 0
	for i := range d.Components {
		c := &d.Components[i]
		kind := "bodySection"
		switch i {
		case 0:
			kind = "cover"
		case len(d.Components) - 4:
			kind = "hymnLyrics"
		case len(d.Components) - 3:
			kind = "backSummary"
		case len(d.Components) - 2:
			kind = "announcements"
		case len(d.Components) - 1:
			kind = "victoriesAndPrayers"
		}
		if c.Type != kind || len(c.Illustrations) > 0 {
			return ErrComponentEdit
		}
		blocks := componentBlocks(c)
		for j, b := range blocks {
			ranges := origins[b.ID]
			if len(ranges) == 0 {
				return ErrComponentEdit
			}
			delete(origins, b.ID)
			if err := addHistoryBlock(d, c, b, ranges, &slots, &hymnY); err != nil {
				return err
			}
			if i >= len(d.Components)-3 {
				back := d.LayoutManifest.Pages[n-1].Slots
				box := &back[len(back)-1].Box
				positionHistoryBack(box, d.Pages[n-1], kind, b.Style, ranges[len(ranges)-1].End, j, len(blocks))
			}
		}
	}
	for i := range d.LayoutManifest.Pages[n-2].FixedSlots {
		s := &d.LayoutManifest.Pages[n-2].FixedSlots[i]
		if s.Element == "hymnLabel" {
			s.Box.Y = math.Max(.02, hymnY-.052)
			s.Box.Height = .027
		}
	}
	for _, page := range d.LayoutManifest.Pages {
		if len(page.Slots) == 0 {
			return ErrComponentEdit
		}
	}
	if len(origins) > 0 {
		return ErrComponentEdit
	}
	return nil
}

// Seed v13 reading order between the fixed headings. The renderer measures
// the resulting text independently. Original PDF source boxes stay untouched.
func positionHistoryBack(box *Box, sheet Page, kind string, style ParagraphStyle, length, index, count int) {
	first, end := .06, .24
	switch kind {
	case "backSummary":
		// The composer normalizes slot height to line height. A short excerpt
		// must still clear the sidebar before the announcements heading.
		if count == 1 {
			lines := math.Ceil(float64(length) * style.FontSize / (sheet.Width * box.Width))
			first = math.Max(first, .19-.025-lines*style.LineHeight/sheet.Height)
		}
		box.Height = math.Max(box.Height, (.19-first)/float64(count))
	case "announcements":
		first, end = .265, .44
	case "victoriesAndPrayers":
		first, end = .465, .97
	}
	box.Y = first + float64(math.Min(.019, (end-first)/float64(count))*float64(index))
}

func addHistoryBlock(d *Document, c *Component, b *Block, ranges []HistoryOrigin, slots *int, hymnY *float64) error {
	offset, prior, si := 0, 0, 0
	lastSlot := ""
	for _, o := range ranges {
		if o.Start != offset || o.Page < prior || o.End > MaxDocumentBytes {
			return ErrComponentEdit
		}
		page := &d.LayoutManifest.Pages[o.Page-1]
		y := .06
		if o.Page == 2 {
			y = .30
		} else if o.Page > 2 {
			y = .085
		}
		box := Box{X: .075, Y: y + float64(.021*float64(len(page.Slots))), Width: .85, Height: .016}
		switch c.Type {
		case "cover":
			if o.Page != 1 {
				return ErrComponentEdit
			}
			box = Box{X: .15, Y: .3 + float64(.019*float64(len(page.Slots))), Width: .78, Height: .016}
		case "bodySection":
			if o.Page < 2 || o.Page >= len(d.Pages) {
				return ErrComponentEdit
			}
		case "hymnLyrics":
			if o.Page != len(d.Pages)-1 {
				return ErrComponentEdit
			}
			*hymnY = math.Min(*hymnY, o.Box.Y)
			// Multiple fields can share one printed heading. Keep their source
			// boxes in the evidence, but derive independent slots for the reader.
			box = historyHymnBox(c, b.ID, o)
		default:
			if o.Page != len(d.Pages) {
				return ErrComponentEdit
			}
			box = Box{X: .15, Y: .06 + float64(.019*float64(len(page.Slots))), Width: .78, Height: .016}
		}
		if o.Column != 0 && c.Type != "hymnLyrics" {
			return ErrComponentEdit
		}
		if o.Page != prior {
			*slots++
			id := fmt.Sprintf("history-slot-%d", *slots)
			page.Slots = append(page.Slots, Slot{ID: id, ComponentID: c.ID, BlockID: b.ID, Box: box, ContinuationOf: lastSlot})
			lastSlot = id
		}
		slot := &page.Slots[len(page.Slots)-1]
		for offset < o.End {
			if si >= len(b.Sentences) {
				return ErrComponentEdit
			}
			sentence := &b.Sentences[si]
			if sentence.Source != nil {
				return ErrComponentEdit
			}
			size := 0
			for _, span := range sentence.Spans {
				if strings.ContainsAny(span.Text, "\x00\ufffd") {
					return ErrComponentEdit
				}
				size += utf8.RuneCountInString(span.Text)
			}
			if size == 0 || offset+size > o.End {
				return ErrComponentEdit
			}
			sentence.Source = &SourceLocation{Page: o.Page, Box: o.Box}
			slot.Fragments = append(slot.Fragments, Fragment{SentenceID: sentence.ID, End: size})
			offset += size
			si++
		}
		prior = o.Page
	}
	if si != len(b.Sentences) {
		return ErrComponentEdit
	}
	return nil
}

// Lyrics flow within the original column. Number, title and source take
// distinct positions on the same row when all share the same source line.
func historyHymnBox(c *Component, id string, o HistoryOrigin) Box {
	x, w := .11, .398
	if o.Column == 2 {
		x = .53
	}
	if o.Column == 0 {
		w = .78
	}
	box := Box{X: x, Y: o.Box.Y, Width: w, Height: .016}
	if c.HymnLyrics == nil {
		return box
	}
	for _, h := range c.HymnLyrics.Hymns {
		if h.Number != nil && h.Number.ID == id {
			box.Width = .04
			box.Height = .019
			break
		}
		if h.SourceLabel != nil && h.SourceLabel.ID == id {
			box.X += .24
			box.Width = .15
			box.Height = .019
			break
		}
		if h.Title.ID == id {
			if h.Number != nil {
				box.X += .045
				box.Width -= .045
			}
			if h.SourceLabel != nil {
				box.Width = .235 - (box.X - x)
			}
			box.Height = .019
			break
		}
	}
	return box
}
