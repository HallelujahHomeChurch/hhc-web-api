package onlinebulletins

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
)

func TestPaperSourceLinesPreserveCanonicalTextAndScalarRanges(t *testing.T) {
	const width, height = 595.32, 841.92
	line := func(x, y, w, fontSize float64, column int, text, font string) geometryLine {
		right := .49
		if column == 1 {
			right = .95
		}
		return geometryLine{page: 19, column: column, width: width, height: height, right: right, parts: []GeometryText{{
			Text: text, FontFamily: font, FontSize: fontSize,
			Box: Box{X: x / width, Y: y / height, Width: w / width, Height: fontSize / height},
		}}}
	}
	first := line(332.5, 313.3, 145, 13, 1, "再唱這一行", "MingLiU")
	next := line(344.4, 327.4, 120, 13, 1, "再唱這一行。新的𠮷", "Kai")
	last := line(344.4, 355.3, 120, 13, 1, "再唱最後一行", "MingLiU")
	lines := []geometryLine{first, next, last}
	legacy, legacySlots, _, err := paragraphBlock("hymns", 5, lines)
	if err != nil {
		t.Fatal(err)
	}
	block, slots, _, err := buildParagraphBlock("hymns", 5, lines, true)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(legacy, block) {
		t.Fatal("source lines changed canonical sentences or paragraph style")
	}
	if len(legacySlots) != 1 || len(slots) != 3 {
		t.Fatalf("legacy slots = %d, paper slots = %d, want 1 and 3", len(legacySlots), len(slots))
	}
	s0, s1 := block.Sentences[0].ID, block.Sentences[1].ID
	want := [][]Fragment{
		{{SentenceID: s0, Start: 0, End: 5}},
		{{SentenceID: s0, Start: 5, End: 11}, {SentenceID: s1, Start: 0, End: 3}},
		{{SentenceID: s1, Start: 3, End: 9}},
	}
	for i, slot := range slots {
		if !slot.SourceLine || slot.sourcePage != 19 || slot.Box.Y != lines[i].parts[0].Box.Y || slot.Box.X != lines[i].parts[0].Box.X {
			t.Fatalf("slot %d lost source line geometry: %+v", i, slot)
		}
		if !reflect.DeepEqual(slot.Fragments, want[i]) {
			t.Fatalf("slot %d fragments: %+v, want %+v", i, slot.Fragments, want[i])
		}
		if i > 0 && slot.ContinuationOf != slots[i-1].ID {
			t.Fatalf("slot %d lost continuation link", i)
		}
	}
}

func TestPaperSourceLinesKeepUnchangedBlocksAndReflowEditedBlock(t *testing.T) {
	current := validDocument(4)
	snapshot := ConversionTemplateSettings()
	current.TemplateSnapshot = &snapshot
	current.LayoutManifest.RendererVersion = "v12"
	current.LayoutManifest.RendererArtifactSha256 = RendererV12SHA256
	block := &current.Components[1].BodySection.Blocks[0]
	block.Sentences[0].Spans[0].Text = "再次再唱這一行"
	layout := &current.LayoutManifest.Pages[1]
	var first *Slot
	for i := range layout.Slots {
		if layout.Slots[i].BlockID == block.ID {
			first = &layout.Slots[i]
			break
		}
	}
	if first == nil {
		t.Fatal("fixture layout does not select the body block")
	}
	first.SourceLine = true
	first.Fragments[0].End = 3
	second := *first
	second.ID = first.ID + "-second"
	second.ContinuationOf = first.ID
	second.Box.Y += .03
	second.Fragments = []Fragment{{SentenceID: block.Sentences[0].ID, Start: 3, End: 7}}
	layout.Slots = append(layout.Slots, second)
	raw, err := json.Marshal(current.Components)
	if err != nil {
		t.Fatal(err)
	}
	var edited []Component
	if err := json.Unmarshal(raw, &edited); err != nil {
		t.Fatal(err)
	}
	unchanged, err := EditComponents(current, edited)
	if err != nil || !reflect.DeepEqual(unchanged.LayoutManifest.Pages[1].Slots, layout.Slots) {
		t.Fatalf("unchanged edit lost source line geometry: %v", err)
	}
	edited[1].BodySection.Blocks[0].Sentences[0].Spans[0].Text = "另一句同樣多的字"
	changed, err := EditComponents(current, edited)
	if err != nil {
		t.Fatal(err)
	}
	var slots []Slot
	for _, slot := range changed.LayoutManifest.Pages[1].Slots {
		if slot.BlockID == block.ID {
			slots = append(slots, slot)
		}
	}
	if len(slots) != 1 || slots[0].SourceLine || slots[0].Fragments[0].End != 8 {
		t.Fatalf("changed paragraph retained stale line offsets: %+v", slots)
	}
}

func TestRecognitionPaperSourceBodyRetainsExactLeftAndParagraphGap(t *testing.T) {
	source, pages, results := recognitionDocumentFixture(t)
	canonical, template := candidateIssue(), ConversionTemplateSettings()
	assets := validDocument(4).LayoutManifest.Assets
	old, _, err := AssembleRecognition(source, pages, results, canonical, template, assets)
	if err != nil {
		t.Fatal(err)
	}
	next, _, err := assembleRecognition(source, pages, results, canonical, template, assets, true)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		for _, slot := range next.Document.LayoutManifest.Pages[i].Slots {
			if slot.ComponentID == "hymns" {
				continue
			}
			for _, before := range old.Document.LayoutManifest.Pages[i].Slots {
				if before.BlockID != slot.BlockID {
					continue
				}
				for _, component := range old.Document.Components {
					if component.ID != slot.ComponentID || component.BodySection == nil {
						continue
					}
					for _, block := range component.BodySection.Blocks {
						if block.ID != slot.BlockID {
							continue
						}
						if !slot.SourceLine {
							t.Fatal("verified native prose was assigned a flowing paragraph box")
						}
						wantRight := min(1, before.Box.X+before.Box.Width+block.Style.FontSize/2/source.Pages[i].Width)
						if math.Abs(slot.Box.X+slot.Box.Width-wantRight) > 1e-6 {
							t.Fatal("native prose needs half an em for substitute font overhang")
						}
					}
				}
			}
		}
	}
	if !reflect.DeepEqual(old.Document.Components, next.Document.Components) {
		t.Fatal("changed canonical content while restoring source lines")
	}
}

func TestPaperSourceFixedCoverTitleAndSubtitleShareNativeRow(t *testing.T) {
	box := func(x, y, width float64) Box { return Box{X: x, Y: y, Width: width, Height: .02} }
	line := RecognitionText{Text: "原稿　附題", Box: box(.2, .25, .25),
		Characters: []Box{box(.2, .25, .025), box(.225, .25, .025), {}, box(.4, .25, .025), box(.425, .25, .025)}}
	page := RecognitionPage{Height: 842, Width: 595, Native: []RecognitionText{line}}
	layout := LayoutPage{FixedSlots: []FixedSlot{
		{Element: "title", Box: box(.27, .25, .6), Style: ParagraphStyle{FontSize: 12, LineHeight: 14}},
		{Element: "subtitle", Box: box(.27, .28, .6), Style: ParagraphStyle{FontSize: 12, LineHeight: 14}},
	}}
	alignFixedText(&layout, page, map[string]string{"title": "原稿", "subtitle": "附題"})
	main, sub := layout.FixedSlots[0], layout.FixedSlots[1]
	if !main.SourcePosition || !sub.SourcePosition || main.Box.Y != sub.Box.Y || main.Box.X >= sub.Box.X {
		t.Fatalf("canonical cover texts left the same source row: %+v %+v", main, sub)
	}
	if main.Box.X+main.Box.Width > sub.Box.X || sub.Box.X+sub.Box.Width < .86 {
		t.Fatalf("inline cover fields did not reserve separate fit widths: %+v %+v", main, sub)
	}
	page.Native = append(page.Native, line)
	if _, ok := exactNativeFixedBox(page, "附題"); ok {
		t.Fatal("ambiguous source region was accepted")
	}
}
