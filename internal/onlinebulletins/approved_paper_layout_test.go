package onlinebulletins

import "testing"

func TestApprovedPaperLayoutIsBoundToEditionAndBytes(t *testing.T) {
	const approved = "6f9a6320947d123c773a9f0798330a3b332afc20b4a4a17e877375121f974ec3"
	if !IsApprovedPaperLayout(1749, approved) || IsApprovedPaperLayout(1750, approved) || IsApprovedPaperLayout(1749, approved[:63]+"0") {
		t.Fatal("approval must match this edition and its exact reviewed content hash")
	}
	if _, _, ok := DecodeApprovedPaperLayout([]byte(`{"document":{},"canonicalMetadata":{"issueNumber":1749}}`)); ok {
		t.Fatal("unreviewed bytes were accepted")
	}
}
