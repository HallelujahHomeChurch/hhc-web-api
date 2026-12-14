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
