package onlinebulletins

import "regexp"

// HistoryReview binds delegated verification to one exact worker result.
// It is never an assertion of personal review by the authenticated operator.
type HistoryReview struct {
	Locale               string `json:"locale"`
	Revision             int64  `json:"revision"`
	ContentHash          string `json:"contentHash"`
	LayoutValidationHash string `json:"layoutValidationHash"`
	PageCount            int    `json:"pageCount"`
	ReviewDigest         string `json:"reviewDigest"`
}

type HistoryReleaseInput struct {
	Review           *HistoryReview `json:"review,omitempty"`
	Action           string         `json:"action"`
	CanonicalVersion int64          `json:"canonicalVersion"`
	TargetVersion    int64          `json:"targetVersion"`
	SourceChecksum   string         `json:"sourceChecksum"`
	DryRun           bool           `json:"dryRun"`
	PlanHash         string         `json:"planHash,omitempty"`
}
type HistoryReleaseResult struct {
	Action         string `json:"action"`
	DryRun         bool   `json:"dryRun"`
	PlanHash       string `json:"planHash"`
	SourceRevision int64  `json:"sourceRevision"`
	TargetRevision int64  `json:"targetRevision"`
}

var releaseDigest = regexp.MustCompile("^[0-9a-f]{64}$")

func (in HistoryReleaseInput) Valid() bool {
	if in.CanonicalVersion < 1 || in.TargetVersion < 0 || !releaseDigest.MatchString(in.SourceChecksum) ||
		(in.DryRun && in.PlanHash != "") || (!in.DryRun && !releaseDigest.MatchString(in.PlanHash)) {
		return false
	}
	if in.Action == "review" {
		r := in.Review
		return r != nil && (r.Locale == "zh-Hant" || (r.Locale == "zh-Hans" && in.TargetVersion > 0)) &&
			r.Revision > 0 && r.PageCount >= 1 && r.PageCount <= 80 &&
			releaseDigest.MatchString(r.ContentHash) && releaseDigest.MatchString(r.LayoutValidationHash) && releaseDigest.MatchString(r.ReviewDigest)
	}
	return in.Review == nil && (in.Action == "convert" || (in.Action == "publish" || in.Action == "withdraw") && in.TargetVersion > 0)
}
