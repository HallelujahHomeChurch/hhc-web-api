package postgres

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
)

func TestHistoryRelease(t *testing.T) {
	t.Run("both PDFs", func(t *testing.T) { testHistoryRelease(t, true) })
	t.Run("only original PDF", func(t *testing.T) { testHistoryRelease(t, false) })
}

func testHistoryRelease(t *testing.T, hansPDF bool) {
	repo, id, now := seedHistoricalConversion(t, hansPDF)
	ctx, actor := bulletinAuditContext(), postgresBulletinAuditActor
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		_, err := repo.db.Exec(`DELETE FROM hhc_web.online_bulletin_reader_receipt WHERE document_id IN (SELECT id FROM hhc_web.online_bulletin_document WHERE issue_id=$1)`, id)
		if err != nil {
			t.Error(err)
		}
	})
	state := func(locale string) onlinebulletins.AdminState {
		t.Helper()
		st, err := repo.OnlineBulletinState(ctx, id, "general", locale)
		check(err)
		return st
	}
	snapshot := func() string {
		t.Helper()
		var out string
		check(repo.db.QueryRow(`WITH docs AS (SELECT * FROM hhc_web.online_bulletin_document WHERE issue_id=$1)
 SELECT jsonb_build_array(
 (SELECT version FROM hhc_web.bulletin_issue WHERE id=$1),
 (SELECT jsonb_agg(to_jsonb(v) ORDER BY locale) FROM hhc_web.bulletin_version v WHERE issue_id=$1),
 (SELECT jsonb_agg(to_jsonb(d) ORDER BY content_locale) FROM docs d),
 (SELECT count(*) FROM hhc_web.online_bulletin_conversion_job WHERE issue_id=$1),
 (SELECT count(*) FROM hhc_web.online_bulletin_publication WHERE document_id IN (SELECT id FROM docs)),
 (SELECT count(*) FROM hhc_web.bulletin_history_approval WHERE document_id IN (SELECT id FROM docs) AND revoked_at IS NULL),
 (SELECT count(*) FROM hhc_web.outbox_event))::text`, id).Scan(&out))
		return out
	}
	source := state("zh-Hant")
	request := func(action string) (int64, onlinebulletins.HistoryReleaseInput) {
		t.Helper()
		s := state("zh-Hant")
		in := onlinebulletins.HistoryReleaseInput{Action: action, CanonicalVersion: s.CanonicalVersion, SourceChecksum: s.Local.Document.SourceAssetChecksum, DryRun: true}
		if action != "convert" {
			in.TargetVersion = state("zh-Hans").Version
		}
		return s.Version, in
	}
	apply := func(action string) {
		t.Helper()
		version, in := request(action)
		before := snapshot()
		plan, err := repo.HistoryRelease(ctx, id, version, in, actor, now)
		check(err)
		if !plan.DryRun || plan.Action != action || len(plan.PlanHash) != 64 || plan.SourceRevision != source.Local.Revision || snapshot() != before {
			t.Fatal(action, "invalid preview or preview persisted writes")
		}
		in.DryRun = false
		in.PlanHash = strings.Repeat("0", 64)
		if _, err = repo.HistoryRelease(ctx, id, version, in, actor, now); !errors.Is(err, bulletins.ErrPrecondition) || snapshot() != before {
			t.Fatal(action, "stale plan not rejected safely", err)
		}
		in.PlanHash = plan.PlanHash
		result, err := repo.HistoryRelease(ctx, id, version, in, actor, now)
		check(err)
		plan.DryRun = false
		if result != plan {
			t.Fatal(action, "commit differs from preview")
		}
		after := snapshot()
		if _, err = repo.HistoryRelease(ctx, id, version, in, actor, now); !errors.Is(err, bulletins.ErrPrecondition) || snapshot() != after {
			t.Fatal(action, "previously committed plan remained valid", err)
		}
	}
	visible := func(allowed bool) {
		t.Helper()
		number := source.CanonicalMetadata.IssueNumber
		for _, locale := range []string{"zh-Hant", "zh-Hans"} {
			hasPDF := locale == "zh-Hant" || hansPDF
			list, err := repo.DiscoverOnlineBulletins(ctx, "general", []string{locale}, 0, 10, onlinebulletins.DiscoveryFilter{IssueNumber: &number})
			check(err)
			if allowed || hasPDF {
				if len(list.Items) != 1 || list.Items[0].PDFPublished != hasPDF || (list.Items[0].Download != nil) != hasPDF || (list.Items[0].OnlineRevision != nil) != allowed {
					t.Fatal(locale, "wrong PDF or reading availability", allowed)
				}
			} else if len(list.Items) != 0 {
				t.Fatal("phantom PDF")
			}
			opened, err := repo.OpenOnlineBulletin(ctx, id, "general", locale, platform.NewID(), "privacy-v1", onlinebulletins.ReaderAccessInput{ClientRequestID: platform.NewID()}, now)
			if !allowed {
				if !errors.Is(err, bulletins.ErrNotFound) {
					t.Fatal(locale, "unapproved reading opened", err)
				}
				continue
			}
			check(err)
			st := state(locale)
			if opened.Document.DocumentID != st.DocumentID || opened.Document.Revision != st.Local.Revision || opened.Document.CanonicalMetadata != st.CanonicalMetadata || opened.Document.PDFPublished != hasPDF {
				t.Fatal(locale, "wrong published document or metadata")
			}
		}
	}
	apply("convert")
	hans, _ := finishHistoricalConversion(t, repo, id, now)
	visible(false)
	version, in := request("publish")
	before := snapshot()
	if _, err := repo.HistoryRelease(ctx, id, version, in, actor, now); err == nil || snapshot() != before {
		t.Fatal("single confirmation accepted")
	}
	_, err := repo.ConfirmOnlineBulletin(ctx, id, "general", "zh-Hans", onlinebulletins.ConfirmInput{CanonicalVersion: hans.CanonicalVersion, OnlineVersion: hans.Version, Revision: hans.Local.Revision, LayoutValidationHash: hans.Local.Document.LayoutManifest.LayoutValidationHash, PageCount: len(hans.Local.Document.Pages), AcceptedIssues: []onlinebulletins.ReviewIssue{}}, actor, now)
	check(err)
	apply("publish")
	for _, locale := range []string{"zh-Hant", "zh-Hans"} {
		st := state(locale)
		if _, err := repo.UnpublishOnlineBulletin(ctx, id, "general", locale, st.CanonicalVersion, st.Version, actor, now); !errors.Is(err, bulletins.ErrNotFound) {
			t.Fatal(locale, "one-sided unpublish was not blocked", err)
		}
	}
	visible(true)
	apply("withdraw")
	visible(false)
	var auto bool
	check(repo.db.QueryRow(`SELECT EXISTS(SELECT FROM hhc_web.outbox_event WHERE event_type='bulletin.online.publish_simplified' OR event_type LIKE '%notif%')`).Scan(&auto))
	if auto {
		t.Fatal("history triggered automatic release or notification")
	}
}

func TestHistoryReleaseRejectsExistingConversion(t *testing.T) {
	repo, id, now := seedHistoricalConversion(t, true)
	ctx, actor := bulletinAuditContext(), postgresBulletinAuditActor
	source, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
	if err != nil {
		t.Fatal(err)
	}
	in := onlinebulletins.HistoryReleaseInput{Action: "convert", CanonicalVersion: source.CanonicalVersion, SourceChecksum: source.Local.Document.SourceAssetChecksum, DryRun: true}
	plan, err := repo.HistoryRelease(ctx, id, source.Version, in, actor, now)
	if err != nil {
		t.Fatal(err)
	}
	in.DryRun, in.PlanHash = false, plan.PlanHash
	if _, err = repo.HistoryRelease(ctx, id, source.Version, in, actor, now); err != nil {
		t.Fatal(err)
	}
	target, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hans")
	if err != nil || target.Conversion == nil {
		t.Fatal("missing conversion", err)
	}
	in.DryRun, in.PlanHash, in.TargetVersion = true, "", target.Version
	reject := func(status string) {
		t.Helper()
		if _, err := repo.HistoryRelease(ctx, id, source.Version, in, actor, now); !errors.Is(err, bulletins.ErrConflict) {
			t.Fatal(status, "conversion accepted", err)
		}
		current, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hans")
		if err != nil || current.Version != target.Version || current.Conversion == nil || current.Conversion.ID != target.Conversion.ID || current.Conversion.Status != status {
			t.Fatal(status, "conversion changed", err)
		}
	}
	reject("queued")
	job, err := repo.ClaimOnlineBulletinConversion(ctx, now, time.Minute, 3)
	if err != nil || job == nil || job.ID != target.Conversion.ID {
		t.Fatal("claim", err)
	}
	reject("converting")
	if err = repo.FailOnlineBulletinConversion(ctx, *job, "simplified_conversion_failed", nil, now, 1); err != nil {
		t.Fatal(err)
	}
	reject("failed")
}
