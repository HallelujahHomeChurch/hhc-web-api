package onlinebulletins

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// This approval covers the immutable, measured Traditional draft for issue 1749.
const approvedPaperLayoutHash = "6f9a6320947d123c773a9f0798330a3b332afc20b4a4a17e877375121f974ec3"

func IsApprovedPaperLayout(issueNumber int, contentHash string) bool {
	return issueNumber == 1749 && contentHash == approvedPaperLayoutHash
}

func DecodeApprovedPaperLayout(raw json.RawMessage) (Document, CanonicalMetadata, bool) {
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != approvedPaperLayoutHash {
		return Document{}, CanonicalMetadata{}, false
	}
	var submission layoutSubmission
	if decodeLayoutJSON(raw, &submission) != nil {
		return Document{}, CanonicalMetadata{}, false
	}
	doc, metadata := submission.Document, submission.CanonicalMetadata
	frozen, hash, err := MarshalLayoutSubmission(doc, metadata)
	if err != nil || !IsApprovedPaperLayout(metadata.IssueNumber, hash) || !bytes.Equal(raw, frozen) ||
		doc.Series != "general" || doc.ContentLocale != "zh-Hant" ||
		doc.LayoutManifest.RendererVersion != "v12" || doc.LayoutManifest.RendererArtifactSha256 != RendererV12SHA256 {
		return Document{}, CanonicalMetadata{}, false
	}
	if issues, err := ValidateDocument(doc); err != nil || len(issues) != 0 {
		return Document{}, CanonicalMetadata{}, false
	}
	return doc, metadata, true
}
