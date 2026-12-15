package onlinebulletins

import (
	"bufio"
	"bytes"
	"io"
	"regexp"
)

// The Poppler output for these subset names contains Big5 among otherwise
// UTF-8 XML. Only touch a complete, known fontspec line, never text nodes.
type legacyFontXML struct {
	input   *bufio.Reader
	pending []byte
	partial bool
}

var legacyBig5Name = []byte{0xa5, 0xfe, 0xaf, 0x75, 0xc3, 0x43, 0xc5, 0xe9}
var legacyFontPrefix = regexp.MustCompile(`^\t<fontspec (id="8" size="10" family="BAMCWG|id="25" size="13" family="BAMCWG|id="41" size="14" family="AGHVOI|id="64" size="8" family="GCRJVW|id="75" size="11" family="GCRJVW)\+$`)

func (r *legacyFontXML) Read(p []byte) (int, error) {
	if len(r.pending) == 0 {
		line, err := r.input.ReadSlice('\n')
		if len(line) == 0 {
			return 0, err
		}
		r.pending = line
		if !r.partial && err == nil && bytes.HasPrefix(line, []byte("\t<fontspec ")) {
			before, after, found := bytes.Cut(line, legacyBig5Name)
			if found && legacyFontPrefix.Match(before) && bytes.Equal(after, []byte("\" color=\"#000000\"/>\n")) {
				r.pending = bytes.Replace(line, legacyBig5Name, []byte("全真顏體"), 1)
			}
		}
		r.partial = err == bufio.ErrBufferFull
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}
func legacyFontReader(r io.Reader) io.Reader { return &legacyFontXML{input: bufio.NewReader(r)} }
