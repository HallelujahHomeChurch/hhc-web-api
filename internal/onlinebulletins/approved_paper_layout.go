package onlinebulletins

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

const approvedPaperIssue = 1749

// Each immutable Traditional candidate may only replace its reviewed base.
func approvedPaperBaseRevision(contentHash string) int64 {
	switch contentHash {
	case "6f9a6320947d123c773a9f0798330a3b332afc20b4a4a17e877375121f974ec3":
		return 10
	case "0c08edb7a9c20540575df1a89b933982590a6dc7a2e43d88c418b8a3e516e2fe":
		return 12
	default:
		return 0
	}
}

func IsApprovedPaperLayout(issueNumber int, contentHash string) bool {
	return issueNumber == approvedPaperIssue && approvedPaperBaseRevision(contentHash) != 0
}

func DecodeApprovedPaperLayout(raw json.RawMessage) (Document, CanonicalMetadata, int64, bool) {
	sum := sha256.Sum256(raw)
	base := approvedPaperBaseRevision(hex.EncodeToString(sum[:]))
	if base == 0 {
		return Document{}, CanonicalMetadata{}, 0, false
	}
	var submission layoutSubmission
	if decodeLayoutJSON(raw, &submission) != nil {
		return Document{}, CanonicalMetadata{}, 0, false
	}
	doc, metadata := submission.Document, submission.CanonicalMetadata
	frozen, hash, err := MarshalLayoutSubmission(doc, metadata)
	if err != nil || !IsApprovedPaperLayout(metadata.IssueNumber, hash) || !bytes.Equal(raw, frozen) ||
		doc.Series != "general" || doc.ContentLocale != "zh-Hant" ||
		doc.LayoutManifest.RendererVersion != "v12" || doc.LayoutManifest.RendererArtifactSha256 != RendererV12SHA256 {
		return Document{}, CanonicalMetadata{}, 0, false
	}
	if issues, err := ValidateDocument(doc); err != nil || len(issues) != 0 {
		return Document{}, CanonicalMetadata{}, 0, false
	}
	return doc, metadata, base, true
}
