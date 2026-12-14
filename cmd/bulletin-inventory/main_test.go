package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestPreviewOnly(t *testing.T) {
	const input = `{"sources":[],"editions":[{"Number":52,"PDF":true,"Status":"published"}]}`
	var buf bytes.Buffer
	if err := run(strings.NewReader(input), &buf); err != nil || !strings.Contains(buf.String(), `"Action":"add-reading"`) || !strings.Contains(buf.String(), `"CompareRequired":true`) {
		t.Fatal(err, buf.String())
	}
	for _, s := range []string{"null", "{}", "{", "{}{}", input + "{}", "{\"publish\":true}"} {
		buf.Reset()
		if err := run(strings.NewReader(s), &buf); err == nil || buf.Len() != 0 {
			t.Fatalf("accepted malformed input %q", s)
		}
	}
}

func TestRehearsalNeverAssumesApprovalFromMissingRecords(t *testing.T) {
	var out bytes.Buffer
	input := `{"Sources":[{"Name":"1750.pdf","Number":1750,"Series":"general","Locale":"zh-Hant","Kind":"complete","SHA256":"` + strings.Repeat("c", 64) + `"}],"Editions":[],"Evidence":[]}`
	if err := run(strings.NewReader(input), &out); err != nil || !strings.Contains(out.String(), `"Action":"hold"`) {
		t.Fatal(err, out.String())
	}
}
