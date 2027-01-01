package onlinebulletins

import (
	"context"
	"time"
)

// The previous digest is local chain evidence, not article context for the model.
func semanticContinuation(c *RecognitionContinuation) *RecognitionContinuation {
	if c == nil {
		return nil
	}
	copy := *c
	copy.PreviousSHA256 = ""
	return &copy
}

type PageReplay struct {
	JobID, SourceSHA256 string
	Proof               RecognitionProgressProof
	Result              RecognitionResult
	Usage               RecognitionUsage
}
type pageReplayStore interface {
	LoadPageReplay(context.Context, ExtractionJob, int, time.Time) (*PageReplay, error)
}

func (job ExtractionJob) needsFreshPage(n int) bool {
	return job.RecheckOf != "" && (job.RecheckMask == 0 || job.RecheckMask&(1<<(n-1)) != 0)
}

// Reconstruct the original input from today's evidence. Only the file checksum and
// opaque chain digest may differ. All pixels, glyphs, roles and actual context must match.
func (old PageReplay) bind(input RecognitionPage, key RecognitionCheckpoint) (RecognitionCheckpoint, bool) {
	if old.JobID == "" || !old.Usage.ValidVerified() || !hashPattern.MatchString(old.SourceSHA256) || input.CompletenessRecheck {
		return key, false
	}
	prev := input
	prev.SourceSHA256 = old.SourceSHA256
	if input.Continuation != nil {
		prev.Continuation = semanticContinuation(input.Continuation)
		prev.Continuation.PreviousSHA256 = old.Proof.PreviousSHA256
	}
	proof, err := VerifiedRecognitionProgress(prev, old.Result)
	if err != nil || proof != old.Proof {
		return key, false
	}
	result := old.Result
	sig, ok := recognitionSemanticSHA256(input, result)
	if !ok {
		return key, false
	}
	result.SemanticSHA256 = sig
	current, err := VerifiedRecognitionProgress(input, result)
	if err != nil || current.InputSHA256 != key.InputSHA256 {
		return key, false
	}
	key.Result = result
	key.TotalUsage = old.Usage
	key.ReusedFrom = old.JobID
	return key, true
}

// Both independent reviews must identify omissions. Include immediate neighbors
// for split titles. A missing or invalid locator falls back to a full read.
func RepairMask(attempts []UpdateAttempt, total int) int64 {
	if len(attempts) != 2 || total < 1 || total > 40 {
		return 0
	}
	var mask int64
	for _, a := range attempts {
		if a.ErrorCode != "" || a.Plan.Readiness != "incomplete" || len(a.Plan.MissingPages) == 0 {
			return 0
		}
		for _, n := range a.Plan.MissingPages {
			if n < 1 || n > total {
				return 0
			}
			for i := max(1, n-1); i <= min(n+1, total); i++ {
				mask |= 1 << (i - 1)
			}
		}
	}
	if mask == (1<<total)-1 {
		return 0
	}
	return mask
}
