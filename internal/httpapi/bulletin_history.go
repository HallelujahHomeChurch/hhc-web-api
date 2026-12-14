package httpapi

import (
	"context"
	"encoding/hex"
	"fmt"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
)

// HistorySource pins a single reviewed PDF. It confers no online publication authority.
type historySource struct {
	Number int    `json:"issueNumber"`
	Date   string `json:"issueDate"`
	SHA    string `json:"checksumSha256"`
}

func (s historySource) matches(i bulletins.Issue, expected int64) bool {
	digest, err := hex.DecodeString(s.SHA)
	return err == nil && len(digest) == 32 && hex.EncodeToString(digest) == s.SHA && s.Number > 0 && s.Number < 1739 && i.IssueNumber != nil && *i.IssueNumber == s.Number && i.IssueDate == s.Date && i.Version == expected && i.Status == "draft" && i.PublishedAt == nil
}

func (h *Handler) checkHistoryPublication(ctx context.Context, id string, expected int64, in *bulletins.PublishInput, s historySource) error {
	if in.NotifySubscribers || in.Series != "general" || in.Locale != "zh-Hant" || in.OnlinePublication != "" || in.OnlineVersion != nil || h.uploads == nil {
		return bulletins.ErrInvalid
	}
	i, err := h.service.GetIssue(ctx, id)
	if err != nil {
		return err
	}
	if expected != 2 || !s.matches(i, expected) || len(i.Versions) != 1 {
		return bulletins.ErrConflict
	}
	v := i.Versions[0]
	if v.Series != in.Series || v.Locale != in.Locale || v.Status != "draft" || v.PublishedAt != nil || v.PDFAssetID == "" || v.PDFFileName != fmt.Sprintf("%d.pdf", s.Number) {
		return bulletins.ErrConflict
	}
	a, err := h.uploads.Get(ctx, v.PDFAssetID)
	if err != nil {
		return err
	}
	if !ownedBulletinAsset(a, id, v.PDFAssetID, v.Locale) || a.ChecksumSHA256 != s.SHA || a.UploadStatus != "completed" || !a.Scanned() || (a.ProcessingStatus != "ready" && a.ProcessingStatus != "not_required") || a.Purpose != "weekly_bulletin" || a.Visibility != "private" || a.DetectedMIMEType != "application/pdf" {
		return bulletins.ErrConflict
	}
	in.VerifiedHistory = &bulletins.VerifiedHistoryPDF{AssetID: a.ID, SHA: a.ChecksumSHA256, Number: s.Number, Date: s.Date}
	return nil
}
