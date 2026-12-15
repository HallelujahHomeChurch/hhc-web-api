package onlinebulletins

import (
	"slices"
	"testing"
)

func TestRecognitionFullWidthHymnContinuation(t *testing.T) {
	run := func(value string, x, y, w float64) GeometryText {
		return GeometryText{Text: value, FontFamily: "MingLiU", FontSize: 14, Box: sourceArtBox(x, y, w, 14)}
	}
	p := GeometryPage{Number: 3, Width: templateV1Width, Height: templateV1Height, Texts: []GeometryText{
		run("左", 68, 74, 236), run("後", 68, 94, 460), run("尾", 68, 114, 120),
		run("小組詩歌", 68, 154, 55), run("甲", 68, 182, 174), run("乙", 68, 212, 184),
		run("頁碼", 510, 40, 20), run("右", 304, 74, 224), run("丙", 328, 182, 170), run("丁", 328, 212, 170),
	}}
	values := func(p GeometryPage, hymn bool) []string {
		var out []string
		for _, l := range recognitionSourceLines(p, hymn) {
			for _, v := range l.parts {
				out = append(out, v.Text)
			}
		}
		return out
	}
	before := slices.Clone(p.Texts)
	got := values(p, true)
	if !slices.Equal(got, []string{"左", "右", "後", "尾", "小組詩歌", "甲", "乙", "頁碼", "丙", "丁"}) || !slices.Equal(before, p.Texts) {
		t.Fatal("split paragraph, song order, header count or source mutation")
	}
	for _, scenario := range []string{"gap", "missing", "duplicate", "crossing", "pure", "column"} {
		t.Run(scenario, func(t *testing.T) {
			q := p
			q.Texts = slices.Clone(p.Texts)
			switch scenario {
			case "gap":
				q.Texts[7].Box.X += .025
			case "missing":
				q.Texts[3].Text = "標記不明"
			case "duplicate":
				q.Texts = append(q.Texts, run("小組詩歌", 68, 245, 55))
			case "crossing":
				q.Texts[2].Box.Y = 149 / q.Height
			case "pure":
				q.Texts = append(q.Texts[3:7:7], q.Texts[8:]...)
			case "column":
				q.Texts[1].Box.Width = .32
			}
			if _, ok := fullWidthHymnContinuation(q); ok {
				t.Fatal("ambiguous layout reordered")
			}
			original := slices.Clone(q.Texts)
			orderGeometryText(original, true)
			got := values(q, true)
			if len(original) != len(got) {
				t.Fatal("lost source run")
			}
			for j, v := range original {
				if got[j] != v.Text {
					t.Fatal("fallback changed order")
				}
			}
		})
	}
}
