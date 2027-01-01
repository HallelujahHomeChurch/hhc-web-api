package onlinebulletins

import (
	"context"
	"errors"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
)

// Every provider attempt is recorded before further spending. A verification
// repair always needs one final blind read before it can verify a page.
func (c *AzureExtractor) RecognizeVerifiedPage(ctx context.Context, input RecognitionPage, record func(string, RecognitionResult, RecognitionUsage, RecognitionUsage, string) error) (RecognitionResult, RecognitionUsage, error) {
	return c.resumeVerifiedPage(ctx, input, nil, record, nil)
}

func (c *AzureExtractor) resumeVerifiedPage(ctx context.Context, input RecognitionPage, saved *RecognitionCheckpoint, record func(string, RecognitionResult, RecognitionUsage, RecognitionUsage, string) error, reserve func(string, RecognitionUsage) error) (RecognitionResult, RecognitionUsage, error) {
	var total RecognitionUsage
	begin := func(phase string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if reserve != nil {
			return reserve(phase, total)
		}
		return nil
	}
	save := func(phase string, result RecognitionResult, usage RecognitionUsage, err error) error {
		total.InputTokens += usage.InputTokens
		total.OutputTokens += usage.OutputTokens
		total.ReasoningTokens += usage.ReasoningTokens
		total.Requests += usage.Requests
		total.Duration += usage.Duration
		changedModel := total.Model != "" && usage.Model != "" && total.Model != usage.Model
		if changedModel {
			err = ErrRecognition
		}
		if usage.Model != "" && !changedModel {
			total.Model = usage.Model
		}
		code := ""
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			code = "extraction_timeout"
		} else if err != nil {
			code = "recognition_failed"
		}
		if record != nil {
			if changedModel && phase == "verified" {
				phase = "verification"
			}
			if recordErr := record(phase, result, usage, total, code); recordErr != nil {
				return recordErr
			}
		}
		if changedModel {
			return ErrRecognition
		}
		return nil
	}

	var first RecognitionResult
	var usage RecognitionUsage
	var err error
	if saved != nil {
		if saved.Phase != "recognition" || saved.ErrorCode != "" || saved.Page != input.Page || saved.Usage.Requests != 1 || saved.Usage.Model == "" || saved.Usage != saved.TotalUsage || !validMaterializedRecognition(input, saved.Result) {
			return first, total, ErrRecognition
		}
		first, total = saved.Result, saved.Usage
	} else {
		if err := begin("recognition"); err != nil {
			return first, total, err
		}
		first, usage, err = c.RecognizePage(airesponses.WithReviewPass(ctx, 0), input)
		if saveErr := save("recognition", first, usage, err); saveErr != nil {
			return first, total, saveErr
		}
		if err != nil && (usage.Model == "" || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			return first, total, err
		}
	}
	firstSHA, firstOK := recognitionSemanticSHA256(input, first)
	firstOK = firstOK && err == nil && len(first.UnassignedIDs) == 0
	// The second request has original source and continuation, but no prior proposal.
	if err := begin("verification"); err != nil {
		return first, total, err
	}
	result, usage, err := c.RecognizePage(airesponses.WithReviewPass(ctx, 1), input)
	secondSHA, secondOK := recognitionSemanticSHA256(input, result)
	secondOK = secondOK && err == nil && len(result.UnassignedIDs) == 0
	// Only two complete, independently sourced semantic inventories can verify a page.
	checkAgreement := func(result *RecognitionResult, usage RecognitionUsage, err error, signature string, matches bool) error {
		phase := "verification"
		if matches {
			result.SemanticSHA256 = signature
			phase = "verified"
		} else if err == nil {
			err = ErrRecognition
		}
		return save(phase, *result, usage, err)
	}
	agreed := firstOK && secondOK && firstSHA == secondSHA
	if saveErr := checkAgreement(&result, usage, err, secondSHA, agreed); saveErr != nil {
		return result, total, saveErr
	}
	if agreed {
		return result, total, nil
	}
	if usage.Model == "" || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return result, total, err
	}
	// A repair sees the reference. It is never an independent vote.
	reference, referenceSHA, referenceOK := result, secondSHA, secondOK
	if !referenceOK {
		reference, referenceSHA, referenceOK = first, firstSHA, firstOK
	}
	if err := begin("verification"); err != nil {
		return result, total, err
	}
	repaired, usage, err := c.VerifyPage(airesponses.WithReviewPass(ctx, 2), input, reference)
	repairedSHA, repairedOK := recognitionSemanticSHA256(input, repaired)
	repairedOK = repairedOK && err == nil && len(repaired.UnassignedIDs) == 0
	if err == nil && (!repairedOK || referenceOK && repairedSHA != referenceSHA) {
		err = ErrRecognition
	}
	if saveErr := save("verification", repaired, usage, err); saveErr != nil {
		return repaired, total, saveErr
	}
	if err != nil {
		return repaired, total, err
	}

	// Confirm the repair in a source-only request, including when it echoed a valid reference.
	if err := begin("verification"); err != nil {
		return repaired, total, err
	}
	review, usage, err := c.RecognizePage(airesponses.WithReviewPass(ctx, 3), input)
	reviewSHA, reviewOK := recognitionSemanticSHA256(input, review)
	agreed = err == nil && reviewOK && len(review.UnassignedIDs) == 0 && reviewSHA == repairedSHA
	if saveErr := checkAgreement(&review, usage, err, reviewSHA, agreed); saveErr != nil {
		return review, total, saveErr
	}
	if err != nil {
		return review, total, err
	}
	if !agreed {
		return review, total, ErrRecognition
	}
	return review, total, nil
}
