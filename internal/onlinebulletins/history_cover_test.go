package onlinebulletins

import "testing"

// Non-parallel tests only. Production issue IDs and source files stay private.
func RegisterVerseOmissionForTest(t *testing.T, issueID, checksum string, number int) {
	t.Helper()
	key := coverSourceKey(Document{IssueID: issueID, SourceAssetChecksum: checksum})
	if _, ok := coversWithoutVerse[key]; ok {
		t.Fatal("test key overlaps a registered original")
	}
	coversWithoutVerse[key] = number
	t.Cleanup(func() { delete(coversWithoutVerse, key) })
}
