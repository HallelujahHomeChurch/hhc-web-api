package onlinebulletins

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
)

// Only existing fixed elements are aligned to recognized source evidence.
// The source PDF, unapproved artwork and omitted footer content are never
// added to a member document by this step.
func alignPaperSourceFixed(document *Document, source []GeometryPage, recognized []RecognitionPage, canonical CanonicalMetadata, snapshot TemplateSettings) {
	cover := &document.LayoutManifest.Pages[0]
	alignFixedText(cover, recognized[0], map[string]string{
		"title": canonical.Title, "subtitle": canonical.Subtitle,
		"visionMission": "異象使命：" + snapshot.VisionMission, "visionFellowship": "團契行動：" + snapshot.VisionFellowship,
		"visionCommitment": "堅持理想：" + snapshot.VisionCommitment,
	})
	alignPrintedTitleRegions(&document.LayoutManifest.Pages[1], source[1], canonical)
	back := source[len(source)-1]
	backLayout := &document.LayoutManifest.Pages[len(source)-1]
	if frames, issues := backFrameSlots(back); len(issues) == 0 {
		for _, frame := range frames {
			for i := range backLayout.FixedSlots {
				slot := &backLayout.FixedSlots[i]
				if slot.Element == frame.Element {
					slot.Box, slot.SourcePosition = frame.Box, true
				}
			}
		}
	}
	if sidebar, issues := backSidebarSlots(back); len(issues) == 0 {
		for _, field := range sidebar {
			for i := range backLayout.FixedSlots {
				slot := &backLayout.FixedSlots[i]
				if slot.Element == field.Element {
					slot.Box, slot.Style, slot.SourcePosition = field.Box, field.Style, true
				}
			}
		}
	}
	for i := 1; i < len(source)-1; i++ {
		number := strconv.Itoa(i)
		page := source[i]
		var matches []GeometryText
		for _, part := range page.Texts {
			if strings.TrimSpace(part.Text) == number && part.Box.Y < .07 && part.Box.X > .75 && part.FontSize >= 6 && part.FontSize <= 14 {
				matches = append(matches, part)
			}
		}
		if len(matches) == 1 {
			part := matches[0]
			box := part.Box
			box.Width = math.Min(1-box.X, math.Max(box.Width, 2*part.FontSize/page.Width))
			box.Height = math.Max(box.Height, part.FontSize/page.Height)
			if validBox(box) {
				document.LayoutManifest.Pages[i].FixedSlots = append(document.LayoutManifest.Pages[i].FixedSlots, FixedSlot{
					ID: fmt.Sprintf("fixed-%d-pageNumber", i), Element: "pageNumber", Box: box, SourcePosition: true,
					Style: ParagraphStyle{FontSize: part.FontSize, LineHeight: part.FontSize, Align: "left"},
				})
			}
		}
	}
}

func alignFixedText(layout *LayoutPage, source RecognitionPage, values map[string]string) {
	for i := range layout.FixedSlots {
		slot := &layout.FixedSlots[i]
		text := recognitionSemanticText(values[slot.Element])
		if text == "" {
			continue
		}
		if box, ok := exactNativeFixedBox(source, text); ok {
			if slot.Element == "subtitle" {
				// The legal substitute may be wider than the printed glyphs.
				// Keep the native origin and use the rest of the template row.
				box.Width = math.Max(box.Width, slot.Box.X+slot.Box.Width-box.X)
			}
			box.Height = math.Max(box.Height, slot.Style.LineHeight/source.Height)
			if validBox(box) {
				slot.Box, slot.SourcePosition = box, true
			}
		}
	}
}

// Match only one exact text range. Partial native runs need measured characters,
// including when the cover title and subtitle share a single PDF text object.
func exactNativeFixedBox(source RecognitionPage, text string) (Box, bool) {
	var match Box
	count := 0
	for _, part := range source.Native {
		compact := recognitionSemanticText(part.Text)
		if compact == text {
			count++
			match = part.Box
			continue
		}
		occurrences := strings.Count(compact, text)
		if occurrences == 0 {
			continue
		}
		if occurrences > 1 || len(part.Characters) != len([]rune(part.Text)) {
			return Box{}, false
		}
		start := len([]rune(compact[:strings.Index(compact, text)]))
		end := start + len([]rune(text))
		var glyphs []GeometryText
		offset := 0
		for i, char := range []rune(part.Text) {
			if unicode.IsSpace(char) {
				continue
			}
			if offset >= start && offset < end && validBox(part.Characters[i]) {
				glyphs = append(glyphs, GeometryText{Box: part.Characters[i]})
			}
			offset++
		}
		if len(glyphs) == end-start {
			count++
			match = textBounds(glyphs)
		}
	}
	return match, count == 1
}

func alignPrintedTitleRegions(layout *LayoutPage, page GeometryPage, metadata CanonicalMetadata) {
	if metadata.Subtitle == "" || len(page.Images) < 2 || len(page.Images) > 12 {
		return
	}
	var regions [2][]GeometryText
	var boxes [2][]Box
	for _, image := range page.Images {
		y := image.Box.Y * page.Height
		bottom := (image.Box.Y + image.Box.Height) * page.Height
		region := 0
		switch {
		case validBox(image.Box) && y >= 55 && bottom <= 140:
		case validBox(image.Box) && y >= 140 && bottom <= 245:
			region = 1
		default:
			return
		}
		regions[region] = append(regions[region], GeometryText{Box: image.Box})
		boxes[region] = append(boxes[region], image.Box)
	}
	for i := range regions {
		if len(regions[i]) == 0 || !connectedArtworkLayers(boxes[i]) || textBounds(regions[i]).Width < .2 {
			return
		}
	}
	for i := range layout.FixedSlots {
		slot := &layout.FixedSlots[i]
		switch slot.Element {
		case "title":
			slot.Box, slot.SourcePosition = textBounds(regions[0]), true
		case "subtitle":
			slot.Box, slot.SourcePosition = textBounds(regions[1]), true
		}
	}
}
