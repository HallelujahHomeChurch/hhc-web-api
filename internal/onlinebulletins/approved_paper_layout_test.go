package onlinebulletins

import "testing"

func TestApprovedPaperLayoutIsBoundToEditionAndBytes(t *testing.T) {
	const approved = "6f9a6320947d123c773a9f0798330a3b332afc20b4a4a17e877375121f974ec3"
	const corrected = "0c08edb7a9c20540575df1a89b933982590a6dc7a2e43d88c418b8a3e516e2fe"
	for hash, base := range map[string]int64{approved: 10, corrected: 12} {
		if !IsApprovedPaperLayout(1749, hash) || IsApprovedPaperLayout(1750, hash) || IsApprovedPaperLayout(1749, hash[:63]+"0") {
			t.Fatal("approval must match this edition and its exact reviewed content hash")
		}
		if approvedPaperBaseRevision(hash) != base {
			t.Fatal("approval must require the reviewed published revision")
		}
	}
	if _, _, _, ok := DecodeApprovedPaperLayout([]byte(`{"document":{},"canonicalMetadata":{"issueNumber":1749}}`)); ok {
		t.Fatal("unreviewed bytes were accepted")
	}
}
