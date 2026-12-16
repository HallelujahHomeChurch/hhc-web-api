package onlinebulletins

import "regexp"

type HistoryReleaseInput struct {
	Action           string `json:"action"`
	CanonicalVersion int64  `json:"canonicalVersion"`
	TargetVersion    int64  `json:"targetVersion"`
	SourceChecksum   string `json:"sourceChecksum"`
	DryRun           bool   `json:"dryRun"`
	PlanHash         string `json:"planHash,omitempty"`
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
	return (in.Action == "convert" || in.Action == "publish" || in.Action == "withdraw") && in.CanonicalVersion > 0 && in.TargetVersion >= 0 && (in.TargetVersion > 0 || in.Action == "convert") && releaseDigest.MatchString(in.SourceChecksum) && ((in.DryRun && in.PlanHash == "") || (!in.DryRun && releaseDigest.MatchString(in.PlanHash)))
}
