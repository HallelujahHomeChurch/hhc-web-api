package onlinebulletins

import (
	"fmt"
	"slices"
	"testing"
)

func TestRecognitionCaptureOrderReservesCapacityForLaterImages(t *testing.T) {
	var parts []SourcePart
	d := GeometryDocument{Pages: make([]GeometryPage, 4)}
	for i := range d.Pages {
		d.Pages[i] = GeometryPage{Number: i + 1, Width: templateV1Width, Height: templateV1Height}
	}
	add := func(page int, x, y, w, h float64) {
		b := sourceArtBox(x, y, w, h)
		d.Pages[page-1].Images = append(d.Pages[page-1].Images, GeometryImage{Box: b})
		parts = append(parts, SourcePart{ID: fmt.Sprintf("i%d", len(parts)), Page: page, Kind: "image", Box: b})
	}
	add(1, 75, 30, 94, 94)
	add(1, 205, 67, 250, 17)
	add(2, 68, 70, 343, 50)
	for i := 0; i < 5; i++ {
		add(2, 180+float64(i)*20, 182, 240, 25)
	}
	add(4, 19, 375, 550, 90)
	add(4, 570, 462, 4, 4)
	before := slices.Clone(parts)
	got := recognitionCaptureOrder(d, parts)
	if len(got) != len(before) || !slices.Equal(parts, before) {
		t.Fatal("catalog was changed")
	}
	for i, index := range []int{0, 1, 8, 9, 2, 3, 4, 5, 6, 7} {
		if got[i] != before[index] {
			t.Fatalf("wrong stable priority at %d", i)
		}
	}
	// Eight images and any number of text parts stay in their original order.
	bounded := append(slices.Clone(parts[:7]), parts[8], SourcePart{Kind: "text", Page: 4})
	d.Pages[1].Images = d.Pages[1].Images[:5]
	if !slices.Equal(recognitionCaptureOrder(d, bounded), bounded) {
		t.Fatal("within-budget capture order changed")
	}
	d.Pages[1].Images = append(d.Pages[1].Images, GeometryImage{Box: sourceArtBox(505, 182, 35, 25)})
	if !slices.Equal(recognitionCaptureOrder(d, parts), parts) {
		t.Fatal("disconnected picture treated as a header layer")
	}
	d.Pages[1].Images[5].Box = sourceArtBox(305, 300, 60, 30)
	if !slices.Equal(recognitionCaptureOrder(d, parts), parts) {
		t.Fatal("body picture deprioritized")
	}
}
