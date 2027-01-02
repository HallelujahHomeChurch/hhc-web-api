package onlinebulletins

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
)

const responseTimeout = 90 * time.Second

func structuredInput(name, instructions string, source []byte, schema any, limit int, png []byte) (airesponses.Input, error) {
	raw, err := json.Marshal(schema)
	if err != nil {
		return airesponses.Input{}, err
	}
	request := airesponses.Input{Text: "SOURCE DATA:\n" + string(source), Instructions: instructions, MaxOutputTokens: limit, ResponseSchema: &airesponses.Schema{Name: name, Schema: raw}}
	if len(png) > 0 {
		request.Images = []string{"data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}
	}
	return request, nil
}

func (c *Extractor) respond(parent context.Context, request airesponses.Input, result any, coordinates ...string) (RecognitionUsage, error) {
	ctx, cancel := context.WithTimeout(parent, responseTimeout)
	defer cancel()
	name := request.ResponseSchema.Name
	protocol := RecognitionProtocolSHA256()
	switch name {
	case "bulletin_update_plan":
		protocol = UpdateProtocolSHA256()
	case "bulletin_layout_repair":
		protocol = layoutRepairProtocolSHA256()
	}
	id := airesponses.RequestID(ctx, append([]string{name, protocol}, coordinates...)...)
	started := time.Now()
	response, err := c.client.Infer(ctx, id, request, 4<<20)
	usage := RecognitionUsage{Requests: 1, Duration: time.Since(started)}
	if ctx.Err() != nil {
		return usage, ctx.Err()
	}
	if len(response.Receipts) == 0 {
		return usage, ErrRecognition
	}
	receipt := response.Receipts[len(response.Receipts)-1]
	if !recognitionModelName.MatchString(receipt.Revision) || receipt.Usage == nil {
		return usage, ErrRecognition
	}
	usage.InputTokens, usage.OutputTokens, usage.ReasoningTokens = receipt.Usage.InputTokens, receipt.Usage.OutputTokens, receipt.Usage.ReasoningTokens
	// An unknown or replayed request is not a rejected page proposal. Preserve
	// token evidence but leave Model unset so recovery cannot start another pass.
	if err != nil || receipt.Outcome != "succeeded" {
		return usage, ErrRecognition
	}
	usage.Model = receipt.Revision
	if !utf8.ValidString(response.Output) {
		return usage, ErrRecognition
	}
	decoder := json.NewDecoder(strings.NewReader(response.Output))
	decoder.DisallowUnknownFields()
	if decoder.Decode(result) != nil || decoder.Decode(new(any)) != io.EOF {
		return usage, ErrRecognition
	}
	return usage, nil
}
