package postgres

import (
	"context"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

type bulletinFixture func() string

func (f bulletinFixture) Infer(context.Context, string, airesponses.Input, int64) (airesponses.Inference, error) {
	output := f()
	if output == "" {
		return airesponses.Inference{}, airesponses.ErrUnknown
	}
	return airesponses.Inference{Output: output, Receipts: []airesponses.Receipt{{Revision: onlinebulletins.RecognitionModelName, Outcome: "succeeded", Usage: &airesponses.Usage{InputTokens: 100, OutputTokens: 100}}}}, nil
}
