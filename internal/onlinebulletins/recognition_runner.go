package onlinebulletins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
)

type RecognitionStore interface {
	LoadRecognitionCheckpoint(context.Context, ExtractionJob, RecognitionCheckpoint, time.Time) (*RecognitionCheckpoint, error)
	SaveRecognitionCheckpoint(context.Context, ExtractionJob, RecognitionCheckpoint, time.Time) error
}

type RecognitionRunner struct {
	Client          *AzureExtractor
	Store           RecognitionStore
	Assets          []Asset
	FontCoverage    FontCoverage
	RendererVersion string
}

func (r RecognitionRunner) Run(ctx context.Context, job ExtractionJob, source GeometryDocument, inputs []RecognitionPage, images map[string]SourceImage) (DocumentCandidate, []ReviewIssue, error) {
	if r.Client == nil || r.Store == nil || r.Client.deployment != RecognitionDeployment || job.TemplateSnapshot == nil || job.ExtractorVersion != RecognitionExtractorVersion() || source.SourceSHA256 != job.SourceAssetChecksum || len(inputs) != len(source.Pages) || len(inputs) < 4 || len(inputs) > 40 {
		return DocumentCandidate{}, nil, ErrRecognition
	}
	var results []RecognitionResult
	inputs = append([]RecognitionPage(nil), inputs...)
	progress, reportsProgress := r.Store.(RecognitionProgressStore)
	// Persist totals only after every prepared input matches the validated source.
	allowed, privacy, err := filterTemplateV1Geometry(source)
	if err != nil || len(privacy) != 0 || len(allowed.Pages) != len(inputs) {
		return DocumentCandidate{}, nil, ErrRecognition
	}
	sourceParts, err := CatalogParts(allowed)
	if err != nil {
		return DocumentCandidate{}, nil, err
	}
	for index, input := range inputs {
		if _, err := recognitionPageBindings(allowed, index, input, sourceParts); err != nil {
			return DocumentCandidate{}, nil, err
		}
	}
	if reportsProgress {
		if err := progress.BeginRecognitionProgress(ctx, job, len(inputs), time.Now().UTC()); err != nil {
			return DocumentCandidate{}, nil, err
		}
	}
	receipt := &RecognitionEvidence{ProtocolSHA256: RecognitionProtocolSHA256(), Deployment: r.Client.deployment, ModelVersion: RecognitionModelVersion, SourceSHA256: source.SourceSHA256}
	var continuation *RecognitionContinuation
	advanced := false
	for index, input := range inputs {
		input.CompletenessRecheck = job.needsFreshPage(input.Page)
		input.Continuation = continuation
		if err := ctx.Err(); err != nil {
			return DocumentCandidate{}, nil, err
		}
		input.Canonical = &job.Canonical.Metadata
		if input.Page != index+1 || input.SourceSHA256 != source.SourceSHA256 || !validRecognitionPage(input) {
			return DocumentCandidate{}, nil, ErrRecognition
		}
		raw, err := json.Marshal(input)
		if err != nil {
			return DocumentCandidate{}, nil, ErrRecognition
		}
		sum := sha256.Sum256(raw)
		key := RecognitionCheckpoint{Canonical: job.Canonical.Metadata, Page: input.Page, Phase: "verified", InputSHA256: hex.EncodeToString(sum[:]), ProtocolSHA256: receipt.ProtocolSHA256, Deployment: receipt.Deployment, ModelVersion: RecognitionModelVersion}
		if reportsProgress {
			if err := progress.StartRecognitionPage(ctx, job, input, time.Now().UTC()); err != nil {
				return DocumentCandidate{}, nil, err
			}
		}
		saved, err := r.Store.LoadRecognitionCheckpoint(ctx, job, key, time.Now().UTC())
		if err != nil {
			return DocumentCandidate{}, nil, err
		}
		if cache, ok := r.Store.(pageReplayStore); ok && saved == nil && !input.CompletenessRecheck {
			old, err := cache.LoadPageReplay(ctx, job, input.Page, time.Now().UTC())
			if err != nil {
				return DocumentCandidate{}, nil, err
			}
			if old != nil {
				if reused, ok := old.bind(input, key); ok {
					if err := r.Store.SaveRecognitionCheckpoint(ctx, job, reused, time.Now().UTC()); err != nil {
						return DocumentCandidate{}, nil, err
					}
					saved = &reused
				}
			}
		}
		if saved != nil && (saved.Canonical != key.Canonical || saved.Page != key.Page || saved.InputSHA256 != key.InputSHA256 || saved.ProtocolSHA256 != key.ProtocolSHA256 || saved.Deployment != key.Deployment || saved.ModelVersion != key.ModelVersion) {
			return DocumentCandidate{}, nil, ErrRecognition
		}
		if saved != nil && saved.ErrorCode != "" {
			if saved.ErrorCode == "extraction_timeout" {
				return DocumentCandidate{}, nil, context.DeadlineExceeded
			}
			return DocumentCandidate{}, nil, ErrRecognition
		}
		var result RecognitionResult
		var total RecognitionUsage
		if saved != nil && saved.Phase == "verified" {
			result, total = saved.Result, saved.TotalUsage
			signature, ok := recognitionSemanticSHA256(input, result)
			if !total.ValidVerified() || !ok || result.SemanticSHA256 != signature || !validMaterializedRecognition(input, result) {
				return DocumentCandidate{}, nil, ErrRecognition
			}
		} else {
			// Budget both reads, a repair and independent confirmation before
			// sending anything. Only newly verified work earns a free continuation.
			if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < 4*responseTimeout+10*time.Second {
				if advanced {
					return DocumentCandidate{}, nil, errRecognitionYield
				}
				return DocumentCandidate{}, nil, context.DeadlineExceeded
			}
			record := func(phase string, result RecognitionResult, usage, aggregate RecognitionUsage, code string) error {
				checkpoint := key
				checkpoint.Phase, checkpoint.Result, checkpoint.Usage, checkpoint.TotalUsage, checkpoint.ErrorCode = phase, result, usage, aggregate, code
				// Reserve lease time for recording even when inference was canceled.
				deadline := time.Now().Add(5 * time.Second)
				if job.LeaseUntil.Before(deadline) {
					deadline = job.LeaseUntil
				}
				persistence, stop := context.WithDeadline(context.WithoutCancel(ctx), deadline)
				defer stop()
				return r.Store.SaveRecognitionCheckpoint(persistence, job, checkpoint, time.Now().UTC())
			}
			result, total, err = r.Client.resumeVerifiedPage(airesponses.WithReviewJob(ctx, "recognition/"+job.ID+"/"+strconv.Itoa(input.Page)), input, saved, record, func(phase string, aggregate RecognitionUsage) error {
				return record(phase, RecognitionResult{}, RecognitionUsage{}, aggregate, RecognitionAttemptPending)
			})
			if err != nil {
				return DocumentCandidate{}, nil, err
			}
			advanced = true
		}
		continuation, err = NextRecognitionContinuation(input, result)
		if err != nil {
			return DocumentCandidate{}, nil, err
		}
		if reportsProgress {
			if err := progress.CompleteRecognitionPage(ctx, job, input, result, saved != nil && saved.Phase == "verified", time.Now().UTC()); err != nil {
				return DocumentCandidate{}, nil, err
			}
		}
		inputs[index] = input
		results = append(results, result)
		receipt.Pages = append(receipt.Pages, RecognitionPageEvidence{Page: input.Page, InputSHA256: key.InputSHA256, SemanticSHA256: result.SemanticSHA256, Usage: total})
	}
	candidate, issues, err := assembleRecognition(source, inputs, results, job.Canonical, *job.TemplateSnapshot, r.Assets, r.RendererVersion)
	if err != nil || candidate.Document == nil {
		return candidate, issues, err
	}
	if r.FontCoverage != nil {
		issues = append(issues, r.FontCoverage.apply(candidate.Document)...)
	}
	if err := attachRecognitionImages(&candidate, results, images); err != nil {
		return DocumentCandidate{}, nil, err
	}
	candidate.Recognition = receipt
	candidate.SourceCoverPNG = append([]byte{}, inputs[0].PNG...)
	if !ValidRecognitionEvidence(receipt, *candidate.Document) {
		return DocumentCandidate{}, nil, ErrRecognition
	}
	// Current-protocol page verification binds exact visual text and topic-frame outcomes before clearing this provisional issue.
	retained := []ReviewIssue{}
	for _, issue := range issues {
		if issue.Code != "recognition_visual_verification_required" {
			retained = append(retained, issue)
		}
	}
	return candidate, RepairSermonBoundary(candidate, retained), nil
}
