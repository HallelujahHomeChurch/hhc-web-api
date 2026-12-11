package postgres

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

func TestRetryCompletedPaperRendererQueuesReviewOnly(t *testing.T) {
	for _, tc := range []struct{ from, digest, to string }{
		{"v11", onlinebulletins.RendererV11SHA256, "v12"},
		{"v12", onlinebulletins.RendererV12SHA256, "v13"},
	} {
		t.Run(tc.from+"-to-"+tc.to, func(t *testing.T) { testRetryCompletedPaperRenderer(t, tc.from, tc.digest, tc.to) })
	}
}

func testRetryCompletedPaperRenderer(t *testing.T, from, digest, to string) {
	db := accessDB(t)
	ctx, now := bulletinAuditContext(), time.Now().UTC()
	repo, source := seedAutomaticUpdateWithRenderer(t, db, now, from, digest)
	issueID := source.Canonical.IssueID
	if _, err := db.Exec(`INSERT INTO hhc_web.online_bulletin_publication(document_id,revision,canonical_metadata,created_by)
		SELECT id,local_revision,$2,'test' FROM hhc_web.online_bulletin_document WHERE id=$1`, source.DocumentID, updateTestJSON(t, source.Canonical.Metadata)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, query := range []string{
			`UPDATE hhc_web.online_bulletin_document SET published_revision=NULL WHERE id=$1`,
			`DELETE FROM hhc_web.online_bulletin_publication WHERE document_id=$1`,
		} {
			if _, err := db.Exec(query, source.DocumentID); err != nil {
				t.Error(err)
			}
		}
	})
	if _, err := db.Exec(`UPDATE hhc_web.online_bulletin_document SET published_revision=local_revision WHERE id=$1`, source.DocumentID); err != nil {
		t.Fatal(err)
	}
	state, err := repo.OnlineBulletinState(ctx, issueID, "general", "zh-Hant")
	if err != nil || state.Local == nil || state.PublishedRevision == nil {
		t.Fatal("missing the existing local or published revision", err)
	}
	var oldSnapshot string
	if err := db.QueryRow(`SELECT snapshot_sha256 FROM hhc_web.online_bulletin_extraction_job WHERE id=$1`, source.ID).Scan(&oldSnapshot); err != nil {
		t.Fatal(err)
	}
	input := onlinebulletins.QueueExtractionInput{
		CanonicalVersion: state.CanonicalVersion,
		OnlineVersion:    state.Version,
		SourceAssetID:    source.SourceAssetID,
		SourceChecksum:   source.SourceAssetChecksum,
		Retry:            true,
	}
	if _, err := repo.QueueOnlineBulletinExtraction(ctx, issueID, input, postgresBulletinAuditActor, now); !errors.Is(err, bulletins.ErrConflict) {
		t.Fatal("completed job was restarted while V12 was disabled", err)
	}
	repo.WithBulletinSourcePaperLayout(to)
	// The existing editor uses a regular manual request after a successful result.
	input.Retry = false
	queued, err := repo.QueueOnlineBulletinExtraction(ctx, issueID, input, postgresBulletinAuditActor, now)
	if err != nil || queued.Job.ID == source.ID || queued.Job.Status != "queued" {
		t.Fatal("completed source did not queue a new review job", err)
	}
	var assetID, checksum, retainedSnapshot string
	var publish bool
	if err := db.QueryRow(`SELECT fresh.auto_publish,fresh.source_asset_id,fresh.source_asset_checksum,old.snapshot_sha256
		FROM hhc_web.online_bulletin_extraction_job fresh JOIN hhc_web.online_bulletin_extraction_job old ON old.id=$2 WHERE fresh.id=$1`, queued.Job.ID, source.ID).
		Scan(&publish, &assetID, &checksum, &retainedSnapshot); err != nil {
		t.Fatal(err)
	}
	if publish || assetID != source.SourceAssetID || checksum != source.SourceAssetChecksum || retainedSnapshot == "" || retainedSnapshot != oldSnapshot {
		t.Fatal("same-source retry altered immutable evidence or inherited publication intent")
	}
	after, err := repo.OnlineBulletinState(ctx, issueID, "general", "zh-Hant")
	if err != nil || !reflect.DeepEqual(after.Local, state.Local) || !reflect.DeepEqual(after.PublishedRevision, state.PublishedRevision) {
		t.Fatal("queueing review changed the editable or published revision", err)
	}
	input.OnlineVersion = queued.Version
	again, err := repo.QueueOnlineBulletinExtraction(ctx, issueID, input, postgresBulletinAuditActor, now)
	if err != nil || again.Job.ID != queued.Job.ID || again.Version != queued.Version {
		t.Fatal("repeated request allocated another job", err)
	}
}
