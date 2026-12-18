package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/publication"
)

func TestPrivateImportHansAttachment(t *testing.T) {
	repo, id, now := seedHistoryLayout(t, false, false, false)
	ctx, actor := bulletinAuditContext(), postgresBulletinAuditActor
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	state, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
	check(err)
	snapshot := func() string {
		var snap string
		check(repo.db.QueryRow(`SELECT jsonb_build_array(d,h,j,r,
 (SELECT count(*) FROM hhc_web.online_bulletin_document WHERE issue_id=d.issue_id),
 (SELECT count(*) FROM hhc_web.online_bulletin_revision WHERE issue_id=d.issue_id),
 (SELECT count(*) FROM hhc_web.bulletin_history_evidence WHERE document_id=d.id),
 (SELECT count(*) FROM hhc_web.online_bulletin_confirmation WHERE document_id=d.id),
 (SELECT count(*) FROM hhc_web.online_bulletin_publication WHERE document_id=d.id))::text
 FROM hhc_web.online_bulletin_document d JOIN hhc_web.bulletin_history_import h ON h.document_id=d.id
 JOIN hhc_web.online_bulletin_layout_job j ON j.id=h.layout_job_id
 JOIN hhc_web.online_bulletin_revision r ON r.document_id=d.id AND r.revision=d.local_revision
 WHERE d.id=$1`, state.DocumentID).Scan(&snap))
		return snap
	}
	original := snapshot()
	ver := state.CanonicalVersion
	review := func(v int64) error {
		in := onlinebulletins.HistoryReleaseInput{Action: "review", CanonicalVersion: v, SourceChecksum: state.Local.Document.SourceAssetChecksum, DryRun: true, Review: evidenceInput(state)}
		_, e := repo.HistoryRelease(ctx, id, state.Version, in, actor, now)
		return e
	}
	check(review(ver))
	input := bulletins.PutVersionInput{Series: "general", Locale: "zh-Hans", Title: "Simplified", PDFAssetID: strings.Repeat("e", 32), PDFFileName: "1368-zh-Hans.pdf", VerifiedAttachmentSHA256: strings.Repeat("f", 64), CompletionCommand: bulletins.UploadCompletionCommand{Key: platform.NewID(), InputHash: sha256.Sum256([]byte("attachment"))}}
	for _, mutate := range []func(*bulletins.PutVersionInput){
		func(v *bulletins.PutVersionInput) { v.VerifiedAttachmentSHA256 = "" },
		func(v *bulletins.PutVersionInput) { v.VerifiedAttachmentSHA256 = "bogus" },
		func(v *bulletins.PutVersionInput) { v.PDFFileName = "other.pdf" },
		func(v *bulletins.PutVersionInput) { v.CompletionCommand.Key = "" },
		func(v *bulletins.PutVersionInput) { v.AutoPublish = true },
		func(v *bulletins.PutVersionInput) { v.NotifySubscribers = true },
	} {
		bad := input
		mutate(&bad)
		if _, err = repo.PutVersion(ctx, id, ver, bad, actor, now); !errors.Is(err, bulletins.ErrConflict) {
			t.Fatal("invalid attachment", err)
		}
	}
	saved, err := repo.PutVersion(ctx, id, ver, input, actor, now)
	check(err)
	replay, err := repo.PutVersion(ctx, id, ver, input, actor, now)
	check(err)
	if replay.Version != ver+1 || saved.Version != replay.Version || snapshot() != original {
		t.Fatal("attachment changed draft")
	}
	if review(ver+1) == nil {
		t.Fatal("unfinished attachment accepted")
	}
	bad := input
	bad.CompletionCommand.Key = platform.NewID()
	if _, err = repo.PutVersion(ctx, id, ver+1, bad, actor, now); err == nil {
		t.Fatal("replacement accepted")
	}
	if _, err = repo.StartPublish(ctx, id, "general", "zh-Hans", ver+1, true, actor, now); err == nil {
		t.Fatal("notification accepted")
	}
	other := platform.NewID()
	otherCtx := auditclient.WithProvenance(context.Background(), other, postgresBulletinAuditRequest)
	if _, err = repo.StartPublish(otherCtx, id, "general", "zh-Hans", ver+1, false, other, now); !errors.Is(err, bulletins.ErrConflict) {
		t.Fatal("actor drift", err)
	}
	update := func(q string) { _, e := repo.db.Exec(q, id); check(e) }
	update(`UPDATE hhc_web.online_bulletin_document SET version=version+1 WHERE issue_id=$1`)
	if _, err = repo.StartPublish(ctx, id, "general", "zh-Hans", ver+1, false, actor, now); !errors.Is(err, bulletins.ErrConflict) {
		t.Fatal("draft drift", err)
	}
	update(`UPDATE hhc_web.online_bulletin_document SET version=version-1 WHERE issue_id=$1`)
	update(`UPDATE hhc_web.bulletin_version SET title='unexpected' WHERE issue_id=$1 AND locale='zh-Hans'`)
	if _, err = repo.StartPublish(ctx, id, "general", "zh-Hans", ver+1, false, actor, now); !errors.Is(err, bulletins.ErrConflict) {
		t.Fatal("title drift", err)
	}
	update(`UPDATE hhc_web.bulletin_version SET title='Simplified' WHERE issue_id=$1 AND locale='zh-Hans'`)
	_, err = repo.StartPublish(ctx, id, "general", "zh-Hans", ver+1, false, actor, now)
	check(err)
	if review(ver+2) == nil {
		t.Fatal("incomplete workflow accepted")
	}
	var e publication.Event
	e.AggregateID = id
	check(repo.db.QueryRow(`UPDATE hhc_web.outbox_event SET status='processing',attempts=1,claimed_until=$2 WHERE aggregate_id=$1 AND event_type='bulletin.publish.ensure_asset' AND status='pending' RETURNING id::text,event_type,payload_json,aggregate_version,attempts,claimed_until`, id, now.Add(time.Minute)).Scan(&e.ID, &e.EventType, &e.Payload, &e.AggregateVersion, &e.Attempts, &e.ClaimedUntil))
	check(repo.CompletePublish(context.Background(), e, "", "", now))
	check(review(ver + 2))
	if snapshot() != original {
		t.Fatal("publication changed private reading")
	}
	tx, err := repo.db.BeginTx(ctx, nil)
	check(err)
	active, err := privateHansImport(ctx, tx, id)
	check(tx.Rollback())
	if err != nil || active {
		t.Fatal("completed receipt still intercepts ordinary editions", err)
	}
	update(`UPDATE hhc_web.publication_workflow SET status='cancelled' WHERE resource_id=$1 AND locale='zh-Hans'`)
	if !errors.Is(review(ver+2), bulletins.ErrConflict) {
		t.Fatal("missing completed workflow accepted")
	}
	update(`UPDATE hhc_web.publication_workflow SET status='completed' WHERE resource_id=$1 AND locale='zh-Hans'`)
	check(review(ver + 2))
	update(`UPDATE hhc_web.bulletin_version SET pdf_sha256=repeat('a',64) WHERE issue_id=$1 AND locale='zh-Hans'`)
	if !errors.Is(review(ver+2), bulletins.ErrConflict) {
		t.Fatal("digest drift accepted")
	}
}

func TestPrivateImportKeepsExistingHansDraft(t *testing.T) {
	repo, id, now := seedHistoryLayout(t, false, false, false)
	// A legacy edition already existed without an attachment receipt.
	_, err := repo.db.Exec(`INSERT INTO hhc_web.bulletin_version(id,issue_id,series,locale,title,subtitle,pdf_asset_id,pdf_file_name,status,version,created_by,updated_by,created_at,updated_at)
 VALUES($1,$2,'general','zh-Hans','Old','','','','draft',1,$3,$3,$4,$4)`, platform.NewID(), id, postgresBulletinAuditActor, now)
	if err != nil {
		t.Fatal(err)
	}
	_, err = repo.PutVersion(bulletinAuditContext(), id, 3, bulletins.PutVersionInput{Series: "general", Locale: "zh-Hans", Title: "Existing", PDFAssetID: strings.Repeat("d", 32), PDFFileName: "legacy.pdf"}, postgresBulletinAuditActor, now)
	if err != nil {
		t.Fatal("existing unpinned draft blocked", err)
	}
}
