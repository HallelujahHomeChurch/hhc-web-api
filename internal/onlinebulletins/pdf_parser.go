package onlinebulletins

import (
	"encoding/xml"
	"errors"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	ErrInvalidGeometry   = errors.New("invalid_pdf_geometry")
	ErrGeometryLimits    = errors.New("pdf_geometry_limit")
	ErrUnsupportedSource = errors.New("unsupported_pdf_source")
)

type GeometryDocument struct {
	SourceSHA256   string
	PopplerVersion string
	Pages          []GeometryPage
}
type GeometryPage struct {
	Number            int
	Width, Height     float64
	Texts             []GeometryText
	Images            []GeometryImage
	Frames            []GeometryFrame
	Glyphs            []GeometryGlyph `json:",omitempty"`
	appendixTitle     bool
	appendixExcluded  bool
	backContentBottom float64 // Set only by the source-table exclusion filter.
}

type GeometryGlyph struct {
	Text string
	Box  Box
}
type GeometryText struct {
	// Private Poppler byte mask, used only for native V13 quotation emphasis.
	boldBytes        string
	boldFace         bool
	Text, FontFamily string
	FontSize         float64
	Box              Box
}
type GeometryImage struct {
	Box           Box
	Width, Height int
	SHA256        string
	source        string
	legacyTile    bool
}

type xmlFont struct {
	ID     string  `xml:"id,attr"`
	Size   float64 `xml:"size,attr"`
	Family string  `xml:"family,attr"`
}
type xmlText struct {
	boldBytes string
	Top       float64 `xml:"top,attr"`
	Left      float64 `xml:"left,attr"`
	Width     float64 `xml:"width,attr"`
	Height    float64 `xml:"height,attr"`
	Font      string  `xml:"font,attr"`
	Text      string
}

// Poppler uses b/i/a as inert inline text wrappers. Never retain href or markup.
func (t *xmlText) UnmarshalXML(decoder *xml.Decoder, start xml.StartElement) error {
	seen := map[string]bool{}
	for _, attribute := range start.Attr {
		if seen[attribute.Name.Local] {
			return ErrInvalidGeometry
		}
		seen[attribute.Name.Local] = true
		if attribute.Name.Local == "font" {
			t.Font = attribute.Value
			continue
		}
		value, err := strconv.ParseFloat(attribute.Value, 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
			return ErrInvalidGeometry
		}
		switch attribute.Name.Local {
		case "top":
			t.Top = value
		case "left":
			t.Left = value
		case "width":
			t.Width = value
		case "height":
			t.Height = value
		default:
			return ErrInvalidGeometry
		}
	}
	for _, name := range []string{"top", "left", "width", "height", "font"} {
		if !seen[name] {
			return ErrInvalidGeometry
		}
	}
	var text strings.Builder
	var bold []byte
	boldDepth := 0
	depth := 1
	for depth > 0 {
		token, err := decoder.Token()
		if err != nil {
			return ErrInvalidGeometry
		}
		switch value := token.(type) {
		case xml.CharData:
			if text.Len()+len(value) > 64<<10 {
				return ErrGeometryLimits
			}
			if boldDepth > 0 {
				for len(bold) < text.Len() {
					bold = append(bold, 0)
				}
				for range len(value) {
					bold = append(bold, 1)
				}
			}
			text.Write(value)
		case xml.StartElement:
			if value.Name.Local != "b" && value.Name.Local != "i" && value.Name.Local != "a" {
				return ErrInvalidGeometry
			}
			if value.Name.Local == "b" {
				boldDepth++
			}
			depth++
			if depth > 8 {
				return ErrGeometryLimits
			}
		case xml.EndElement:
			if value.Name.Local == "b" {
				boldDepth--
			}
			depth--
		case xml.Directive:
			return ErrInvalidGeometry
		}
	}
	t.Text, t.boldBytes = text.String(), string(bold)
	return nil
}

type xmlImage struct {
	Top    float64 `xml:"top,attr"`
	Left   float64 `xml:"left,attr"`
	Width  float64 `xml:"width,attr"`
	Height float64 `xml:"height,attr"`
	Source string  `xml:"src,attr"`
}

func parseGeometryXML(reader io.Reader, sourcePages []Page) (GeometryDocument, error) {
	return parseGeometryXMLForRecognition(reader, sourcePages, false)
}
func parseGeometryXMLForRecognition(reader io.Reader, sourcePages []Page, recognition bool) (GeometryDocument, error) {
	return parseGeometryXMLWithScreens(reader, sourcePages, recognition, nil)
}
func parseGeometryXMLWithScreens(reader io.Reader, sourcePages []Page, recognition bool, screens *screenEvidence) (GeometryDocument, error) {
	screenCount := 0
	appendixScreen := false
	result := GeometryDocument{Pages: []GeometryPage{}}
	if len(sourcePages) < 1 || len(sourcePages) > 40 {
		return result, ErrGeometryLimits
	}
	reader = io.LimitReader(reader, (100<<20)+1)
	if recognition && len(sourcePages) == 12 && sourcePages[11].Width == 595.32 && sourcePages[11].Height == 841.92 {
		reader = legacyFontReader(reader)
	}
	decoder := xml.NewDecoder(reader)
	fonts := map[string]xmlFont{}
	var page *GeometryPage
	var root, closed bool
	textCount, imageCount, tileCount := 0, 0, 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return GeometryDocument{}, ErrInvalidGeometry
		}
		switch value := token.(type) {
		case xml.Directive:
			if string(value) != `DOCTYPE pdf2xml SYSTEM "pdf2xml.dtd"` {
				return GeometryDocument{}, ErrInvalidGeometry
			}
		case xml.StartElement:
			if closed {
				return GeometryDocument{}, ErrInvalidGeometry
			}
			switch value.Name.Local {
			case "pdf2xml":
				if root {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				root = true
			case "page":
				if !root || page != nil || len(result.Pages) >= len(sourcePages) {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				attributes := map[string]string{}
				for _, attribute := range value.Attr {
					attributes[attribute.Name.Local] = attribute.Value
				}
				number, err := strconv.Atoi(attributes["number"])
				if err != nil || number != len(result.Pages)+1 {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				source := sourcePages[number-1]
				width, errW := strconv.ParseFloat(attributes["width"], 64)
				height, errH := strconv.ParseFloat(attributes["height"], 64)
				if errW != nil || errH != nil || !finitePositive(source.Width) || !finitePositive(source.Height) || !finitePositive(width) || !finitePositive(height) || math.Abs(width-source.Width) >= 1 || math.Abs(height-source.Height) >= 1 {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				result.Pages = append(result.Pages, GeometryPage{Number: number, Width: source.Width, Height: source.Height, Texts: []GeometryText{}, Images: []GeometryImage{}})
				page = &result.Pages[len(result.Pages)-1]
			case "fontspec":
				if page == nil {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				var font xmlFont
				if decoder.DecodeElement(&font, &value) != nil || font.ID == "" || font.Family == "" || !finitePositive(font.Size) || font.Size > 192 {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				if previous, exists := fonts[font.ID]; exists && previous != font {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				fonts[font.ID] = font
				if len(fonts) > 4096 {
					return GeometryDocument{}, ErrGeometryLimits
				}
			case "text":
				if page == nil {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				var text xmlText
				if err := decoder.DecodeElement(&text, &value); err != nil {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				if strings.TrimSpace(text.Text) == "" {
					continue
				}
				font, exists := fonts[text.Font]
				box := Box{X: text.Left / page.Width, Y: text.Top / page.Height, Width: text.Width / page.Width, Height: text.Height / page.Height}
				if !exists || !utf8.ValidString(text.Text) || strings.ContainsRune(text.Text, '\uFFFD') {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				textCount++
				if textCount > 250000 {
					return GeometryDocument{}, ErrGeometryLimits
				}
				page.Texts = append(page.Texts, GeometryText{Text: text.Text, boldBytes: text.boldBytes, FontFamily: font.Family, FontSize: font.Size, Box: box})
			case "image":
				if page == nil {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				var image xmlImage
				if decoder.DecodeElement(&image, &value) != nil {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				box := Box{X: image.Left / page.Width, Y: image.Top / page.Height, Width: image.Width / page.Width, Height: image.Height / page.Height}
				// Poppler reports a signed vertical extent on tiny flipped PDF
				// ornaments. Preserve the pixels and validate both endpoints.
				if supportedTemplatePaper(*page) && image.Width >= 3 && image.Width <= 5 && image.Height >= -5 && image.Height <= -3 {
					box.Y = (image.Top + image.Height) / page.Height
					box.Height = -box.Height
				}
				// Some second-page header images start 0.24 pt above the
				// old A4 media box. Record only their visible rectangle.
				if recognition && page.Number == 2 && len(sourcePages) >= 4 && historicalA4(*page) &&
					math.Abs(image.Top+.24) < .001 && image.Height >= 100 && image.Width >= 100 {
					box.Y = 0
					box.Height = (image.Top + image.Height) / page.Height
				}
				if !geometryBox(box) || image.Source == "" {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				if recognition && screens != nil && integerA4(*page) && image.Width == 3.84 && image.Height == -3.84 {
					screenCount++
					if screenCount > 14000 {
						return GeometryDocument{}, ErrGeometryLimits
					}
					if page.Number == len(sourcePages)-1 && len(sourcePages) >= 5 {
						appendixScreen = true
					}
					if len(sourcePages) < 4 || (page.Number != 1 && page.Number != 2 && page.Number != len(sourcePages) && !appendixScreen) || !validBox(box) || !screens.verify(image.Source) {
						return GeometryDocument{}, ErrInvalidGeometry
					}
					continue
				}
				imageCount++
				tile := recognition && historicalA4(*page) && math.Abs(image.Width-3.84) < .00001 && math.Abs(image.Height+3.84) < .00001
				if tile {
					tileCount++
				}
				if imageCount > 200+maxRepeatTiles || imageCount-tileCount > 200 {
					return GeometryDocument{}, ErrGeometryLimits
				}
				page.Images = append(page.Images, GeometryImage{Box: box, source: image.Source, legacyTile: tile})
			case "outline":
				if !root || page != nil || decoder.Skip() != nil {
					return GeometryDocument{}, ErrInvalidGeometry
				}
			default:
				return GeometryDocument{}, ErrInvalidGeometry
			}
		case xml.EndElement:
			switch value.Name.Local {
			case "page":
				if page == nil {
					return GeometryDocument{}, ErrInvalidGeometry
				}
				var sidebar map[GeometryText]Box
				if recognition && page.Number == len(sourcePages)-1 && len(sourcePages) >= 5 {
					if cols := appendixSidebar(*page); cols != nil {
						page.appendixTitle = true
						for i, t := range page.Texts {
							if b, ok := cols[t]; ok {
								page.Texts[i].Box = b
							}
						}
					}
				}
				retained := make([]GeometryText, 0, len(page.Texts))
				for _, text := range page.Texts {
					if (text.Box.Width <= 0 || splitTitleRun(*page, text)) && page.Number == len(sourcePages) {
						if sidebar == nil {
							sidebar = legacySidebarBoxes(*page)
							if recognition && sidebar == nil {
								sidebar = singleGlyphSidebar(*page)
								if sidebar == nil {
									sidebar = integerSidebar(*page)
								}
							}
						}
						if corrected, ok := sidebar[text]; ok {
							text.Box = corrected
						}
					}
					if !geometryBox(text.Box) && !(recognition && page.Number < len(sourcePages)-1 && legacyPaddedRow(*page, text)) {
						if len(sourcePages) >= 4 && page.Number == len(sourcePages) && excludedBackOverflow(*page, text.Box) {
							continue
						}
						return GeometryDocument{}, ErrInvalidGeometry
					}
					retained = append(retained, text)
				}
				page.Texts = retained
				page = nil
			case "pdf2xml":
				closed = true
			default:
				return GeometryDocument{}, ErrInvalidGeometry
			}
		case xml.CharData:
			if strings.TrimSpace(string(value)) != "" {
				return GeometryDocument{}, ErrInvalidGeometry
			}
		}
	}
	if !root || !closed || page != nil || len(result.Pages) != len(sourcePages) {
		return GeometryDocument{}, ErrInvalidGeometry
	}
	if appendixScreen || (len(result.Pages) >= 5 && result.Pages[len(result.Pages)-2].appendixTitle) {
		if !appendixLayout(result.Pages) {
			return GeometryDocument{}, ErrUnsupportedSource
		}
	}
	for index := range result.Pages {
		orderGeometryText(result.Pages[index].Texts, index == len(result.Pages)-2)
	}
	return result, nil
}

// Some exports give offering-list text a width beyond the paper edge. Only
// discard horizontal overflow wholly inside the verified, excluded back band.
func excludedBackOverflow(page GeometryPage, box Box) bool {
	if !((math.Abs(page.Width-templateV1Width) <= .02 && math.Abs(page.Height-templateV1Height) <= .02) || (page.Width == 612 && page.Height == 792)) ||
		!excludedBackWidth(page, box) || box.X < 0 || box.X >= 1 || box.Y*page.Height < 474 ||
		!geometryBox(Box{X: 0, Y: box.Y, Width: 1, Height: box.Height}) {
		return false
	}
	for _, text := range page.Texts {
		top := text.Box.Y * page.Height
		if geometryBox(text.Box) && top >= backAnchorMinimum(page) && top <= 474 && strings.Contains(strings.Join(strings.Fields(text.Text), ""), "主日敬拜服事表") {
			return true
		}
	}
	return false
}

// Two zero-advance vertical glyphs occur in the excluded footer.
// The caller separately proves that this is a final page with a roster.
func excludedBackWidth(page GeometryPage, box Box) bool {
	return finitePositive(box.Width) || (box.Width == 0 && math.Abs(box.X*page.Width-471.34) <= .01 && math.Abs(box.Height*page.Height-9.96) <= .01 && box.Y*page.Height >= 768 && box.Y*page.Height < 775)
}

func finitePositive(value float64) bool {
	return value > 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}
func geometryBox(box Box) bool {
	return finitePositive(box.Width) && finitePositive(box.Height) && !math.IsNaN(box.X) && !math.IsInf(box.X, 0) && !math.IsNaN(box.Y) && !math.IsInf(box.Y, 0) && box.X >= -.002 && box.Y >= -.002 && box.X+box.Width <= 1.002 && box.Y+box.Height <= 1.002
}
func orderGeometryText(texts []GeometryText, columns bool) {
	sort.SliceStable(texts, func(i, j int) bool {
		a, b := texts[i], texts[j]
		if columns && (a.Box.X >= .5) != (b.Box.X >= .5) {
			return a.Box.X < .5
		}
		if math.Round(a.Box.Y/.001) != math.Round(b.Box.Y/.001) {
			return a.Box.Y < b.Box.Y
		}
		return a.Box.X < b.Box.X
	})
}
