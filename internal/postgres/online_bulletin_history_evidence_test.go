package postgres

import (
	"context"
	"errors"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"strings"
	"testing"
)

func evidenceInput(s onlinebulletins.AdminState) *onlinebulletins.HistoryReview {
	d := s.Local.Document
	return &onlinebulletins.HistoryReview{Locale: s.ContentLocale, Revision: s.Local.Revision, ContentHash: d.LayoutManifest.ContentHash, LayoutValidationHash: d.LayoutManifest.LayoutValidationHash, PageCount: len(d.Pages), ReviewDigest: strings.Repeat("c", 64)}
}

func TestHistoryEvidence(t *testing.T) {
	for _, hansPDF := range []bool{false, true} {
		name := "only original PDF"
		if hansPDF {
			name = "both PDFs"
		}
		t.Run(name, func(t *testing.T) {
			repo, id, now := seedHistoryLayout(t, hansPDF, false, hansPDF)
			ctx, actor := bulletinAuditContext(), postgresBulletinAuditActor
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			state := func(locale string) onlinebulletins.AdminState {
				t.Helper()
				s, err := repo.OnlineBulletinState(ctx, id, "general", locale)
				check(err)
				if s.Confirmed {
					t.Fatal("automated evidence became a human confirmation")
				}
				return s
			}
			source := state("zh-Hant")
			count := func() int {
				var n int
				check(repo.db.QueryRow(`SELECT count(*) FROM hhc_web.bulletin_history_evidence e
 JOIN hhc_web.outbox_event o ON o.idempotency_key=e.audit_event_id::text AND o.destination='audit-log'
 WHERE e.source_document_id=$1 AND e.operator_id=$2 AND e.review_mode='delegated_automated_review'
 AND e.review_digest=repeat('c',64) AND o.payload_json->>'action'='cms.bulletin.online.update'`, source.DocumentID, actor).Scan(&n))
				return n
			}
			call := func(action, locale string) {
				t.Helper()
				h := state("zh-Hant")
				in := onlinebulletins.HistoryReleaseInput{Action: action, CanonicalVersion: h.CanonicalVersion, DryRun: true, SourceChecksum: h.Local.Document.SourceAssetChecksum}
				if locale == "zh-Hans" || action == "publish" || action == "withdraw" {
					in.TargetVersion = state("zh-Hans").Version
				}
				if action == "review" {
					in.Review = evidenceInput(state(locale))
				}
				before := count()
				plan, err := repo.HistoryRelease(ctx, id, h.Version, in, actor, now)
				check(err)
				if !plan.DryRun || count() != before || state("zh-Hant").Version != h.Version {
					t.Fatal("preview persisted")
				}
				in.PlanHash, in.DryRun = plan.PlanHash, false
				if action == "review" {
					in.Review.ReviewDigest = strings.Repeat("d", 64)
					if _, err = repo.HistoryRelease(ctx, id, h.Version, in, actor, now); !errors.Is(err, bulletins.ErrPrecondition) || count() != before {
						t.Fatal("plan not bound to review digest", err)
					}
					in.Review.ReviewDigest = strings.Repeat("c", 64)
				}
				_, err = repo.HistoryRelease(ctx, id, h.Version, in, actor, now)
				check(err)
				if action == "review" {
					if count() != before+1 {
						t.Fatal("missing immutable evidence or audit link")
					}
					if _, err = repo.HistoryRelease(ctx, id, h.Version, in, actor, now); !errors.Is(err, bulletins.ErrPrecondition) {
						t.Fatal("replayed review", err)
					}
				}
			}
			call("review", "zh-Hant")
			call("convert", "")
			target, _ := finishHistoricalConversion(t, repo, id, now)
			h := state("zh-Hant")
			in := onlinebulletins.HistoryReleaseInput{Action: "publish", CanonicalVersion: h.CanonicalVersion, TargetVersion: target.Version, DryRun: true, SourceChecksum: h.Local.Document.SourceAssetChecksum}
			if _, err := repo.HistoryRelease(ctx, id, h.Version, in, actor, now); !errors.Is(err, bulletins.ErrConflict) {
				t.Fatal("one-sided publication accepted", err)
			}
			call("review", "zh-Hans")
			call("publish", "")
			if state("zh-Hant").PublishedRevision == nil || state("zh-Hans").PublishedRevision == nil {
				t.Fatal("missing paired publication")
			}
			if !hansPDF {
				testSupplementalHansPDF(t, repo, id, now)
			}
			call("withdraw", "")
			var human int
			check(repo.db.QueryRow(`SELECT count(*) FROM hhc_web.online_bulletin_confirmation c JOIN hhc_web.online_bulletin_document d ON d.id=c.document_id WHERE d.issue_id=$1`, id).Scan(&human))
			if human != 0 || count() != 2 {
				t.Fatal("overwrote confirmation history")
			}
		})
	}
}

func TestHistoryEvidenceRejectsInvalidProof(t *testing.T) {
	repo, id, now := seedHistoryLayout(t, true, false, false)
	ctx, actor := bulletinAuditContext(), postgresBulletinAuditActor
	s, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
	if err != nil {
		t.Fatal(err)
	}
	in := onlinebulletins.HistoryReleaseInput{Action: "review", CanonicalVersion: s.CanonicalVersion, SourceChecksum: s.Local.Document.SourceAssetChecksum, DryRun: true, Review: evidenceInput(s)}
	if _, err = repo.HistoryRelease(context.Background(), id, s.Version, in, actor, now); !errors.Is(err, bulletins.ErrAuditUnavailable) {
		t.Fatal("missing provenance", err)
	}
	for _, change := range []func(*onlinebulletins.HistoryReview){
		func(v *onlinebulletins.HistoryReview) { v.PageCount++ }, func(v *onlinebulletins.HistoryReview) { v.Revision++ },
		func(v *onlinebulletins.HistoryReview) { v.ContentHash = strings.Repeat("1", 64) }, func(v *onlinebulletins.HistoryReview) { v.LayoutValidationHash = strings.Repeat("2", 64) },
	} {
		in.Review = evidenceInput(s)
		change(in.Review)
		if _, err = repo.HistoryRelease(ctx, id, s.Version, in, actor, now); !errors.Is(err, bulletins.ErrConflict) {
			t.Fatal("invalid evidence accepted", err)
		}
	}
	in.Review = evidenceInput(s)
	if _, err = repo.db.Exec(`UPDATE hhc_web.bulletin_history_import SET provenance=jsonb_set(provenance,'{0,end}','1') WHERE document_id=$1`, s.DocumentID); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.HistoryRelease(ctx, id, s.Version, in, actor, now); !errors.Is(err, bulletins.ErrConflict) {
		t.Fatal("tampered source ranges accepted", err)
	}
	if _, err = repo.db.Exec(`DELETE FROM hhc_web.bulletin_history_import WHERE document_id=$1`, s.DocumentID); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.HistoryRelease(ctx, id, s.Version, in, actor, now); !errors.Is(err, bulletins.ErrConflict) {
		t.Fatal("missing provenance accepted", err)
	}
}

func TestHistoryEvidenceRejectsHumanConfirmation(t *testing.T) {
	repo, id, now := seedHistoricalConversion(t, false)
	ctx := bulletinAuditContext()
	s, err := repo.OnlineBulletinState(ctx, id, "general", "zh-Hant")
	if err != nil || !s.Confirmed {
		t.Fatal("missing confirmation", err)
	}
	in := onlinebulletins.HistoryReleaseInput{Action: "review", CanonicalVersion: s.CanonicalVersion, SourceChecksum: s.Local.Document.SourceAssetChecksum, DryRun: true, Review: evidenceInput(s)}
	if _, err = repo.HistoryRelease(ctx, id, s.Version, in, postgresBulletinAuditActor, now); !errors.Is(err, bulletins.ErrConflict) {
		t.Fatal("existing human review duplicated", err)
	}
}
