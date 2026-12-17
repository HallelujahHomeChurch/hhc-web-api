package postgres

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/publication"
)

func testSupplementalHansPDF(t *testing.T, repo *Repository, id string, now time.Time) {
	t.Helper()
	ctx, actor := bulletinAuditContext(), postgresBulletinAuditActor
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, err := repo.db.Exec("DELETE FROM hhc_web.bulletin_hans_pdf_carry WHERE issue_id=$1", id)
		if err != nil {
			t.Error(err)
		}
	})
	original := func() string {
		t.Helper()
		var s string
		check(repo.db.QueryRow(`SELECT jsonb_agg(jsonb_build_array(to_jsonb(d),to_jsonb(a),to_jsonb(p)) ORDER BY d.id)::text
 FROM hhc_web.online_bulletin_document d
 JOIN hhc_web.bulletin_history_current c ON c.document_id=d.id
 JOIN hhc_web.bulletin_history_approval a ON a.document_id=d.id AND a.revision=c.revision
 JOIN hhc_web.online_bulletin_publication p ON p.document_id=d.id AND p.revision=c.revision
 WHERE d.issue_id=$1 HAVING count(*)=2`, id).Scan(&s))
		return s
	}
	before := original()
	unchanged := func() {
		t.Helper()
		if original() != before {
			t.Fatal("published documents or authorizations changed")
		}
	}
	input := bulletins.PutVersionInput{Series: "general", Locale: "zh-Hans", PDFAssetID: strings.Repeat("e", 32), PDFFileName: "1368-zh-Hans.pdf", HistoryPDFSHA256: strings.Repeat("f", 64), PreserveHistoricalReading: true, CompletionCommand: bulletins.UploadCompletionCommand{Key: platform.NewID(), InputHash: sha256.Sum256([]byte("first supplement"))}}
	var ver int64
	check(repo.db.QueryRow(`SELECT i.version,v.title,v.subtitle FROM hhc_web.bulletin_issue i JOIN hhc_web.bulletin_version v ON v.issue_id=i.id WHERE i.id=$1 AND v.series='general' AND v.locale='zh-Hans' AND v.pdf_asset_id=''`, id).Scan(&ver, &input.Title, &input.Subtitle))
	if _, err := New(repo.db).PutVersion(ctx, id, ver, input, actor, now); !errors.Is(err, bulletins.ErrAuditUnavailable) {
		t.Fatal("upload without audit outbox", err)
	}
	for _, change := range []func(*bulletins.PutVersionInput){
		func(v *bulletins.PutVersionInput) { v.PreserveHistoricalReading = false; v.HistoryPDFSHA256 = "" },
		func(v *bulletins.PutVersionInput) { v.Title += "changed" },
		func(v *bulletins.PutVersionInput) { v.NotifySubscribers = true },
		func(v *bulletins.PutVersionInput) { v.HistoryPDFSHA256 = "invalid" },
	} {
		bad := input
		change(&bad)
		if _, err := repo.PutVersion(ctx, id, ver, bad, actor, now); err == nil {
			t.Fatal("unsafe upload accepted")
		}
		unchanged()
	}
	if _, err := repo.PutVersion(ctx, id, ver-1, input, actor, now); !errors.Is(err, bulletins.ErrPrecondition) {
		t.Fatal("stale upload", err)
	}
	saved, err := repo.PutVersion(ctx, id, ver, input, actor, now)
	check(err)
	unchanged()
	replay, err := repo.PutVersion(ctx, id, ver, input, actor, now)
	check(err)
	if saved.Version != ver+1 || replay.Version != saved.Version {
		t.Fatal("upload replay/version")
	}
	if _, err := repo.StartPublish(ctx, id, "general", "zh-Hans", saved.Version, false, actor, now); err == nil {
		t.Fatal("unbound publication accepted")
	}
	unchanged()
	pub := bulletins.PublishInput{Series: "general", Locale: "zh-Hans", PreserveHistoricalReading: true}
	if _, err := New(repo.db).StartPublishSelection(ctx, id, pub, saved.Version, actor, now); !errors.Is(err, bulletins.ErrAuditUnavailable) {
		t.Fatal("publish without audit outbox", err)
	}
	unchanged()
	flow, err := repo.StartPublishSelection(ctx, id, pub, saved.Version, actor, now)
	check(err)
	if flow.AggregateVersion != ver+2 {
		t.Fatal("workflow version")
	}
	unchanged()
	var e publication.Event
	e.AggregateID = id
	check(repo.db.QueryRow(`UPDATE hhc_web.outbox_event SET status='processing',attempts=1,claimed_until=$2 WHERE aggregate_id=$1 AND event_type='bulletin.publish.ensure_asset' AND status='pending' RETURNING id::text,event_type,payload_json,aggregate_version,attempts,claimed_until`, id, now.Add(time.Minute)).Scan(&e.ID, &e.EventType, &e.Payload, &e.AggregateVersion, &e.Attempts, &e.ClaimedUntil))
	check(repo.CompletePublish(context.Background(), e, "", "", now))
	unchanged()
	var asset string
	check(repo.db.QueryRow(`SELECT asset_id FROM hhc_web.bulletin_published_version WHERE issue_id=$1 AND locale='zh-Hans' AND series='general'`, id).Scan(&asset))
	if asset != input.PDFAssetID {
		t.Fatal("wrong PDF published")
	}
	input.CompletionCommand.Key = platform.NewID()
	if _, err := repo.PutVersion(ctx, id, ver+2, input, actor, now); err == nil {
		t.Fatal("replacement accepted")
	}
	unchanged()
}
