package postgres

import (
	"context"
	"database/sql"
	"errors"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"time"
)

func (r *Repository) StartPublishSelection(ctx context.Context, issue string, input bulletins.PublishInput, expected int64, actor string, now time.Time) (bulletins.Workflow, error) {
	if input.OnlinePublication != "" && !r.explicitOnlinePublication {
		return bulletins.Workflow{}, bulletins.ErrOnlinePublicationUnavailable
	}
	if input.OnlinePublication != "" && input.OnlinePublication != "continue_automatic" && input.OnlinePublication != "pdf_only" {
		return bulletins.Workflow{}, bulletins.ErrInvalid
	}
	if input.OnlinePublication != "" && (input.Series != "general" || input.Locale != "zh-Hant") {
		return bulletins.Workflow{}, bulletins.ErrInvalid
	}
	if input.OnlinePublication == "pdf_only" && (input.OnlineVersion == nil || *input.OnlineVersion < 0) {
		return bulletins.Workflow{}, bulletins.ErrInvalid
	}
	if input.PreserveHistoricalReading && r.auditOutbox == nil {
		return bulletins.Workflow{}, bulletins.ErrAuditUnavailable
	}
	if err := r.validateBulletinAudit(ctx, actor); err != nil {
		return bulletins.Workflow{}, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return bulletins.Workflow{}, err
	}
	defer tx.Rollback()
	var canonical int64
	var enabled bool
	err = tx.QueryRowContext(ctx, `SELECT i.version,v.auto_publish FROM hhc_web.bulletin_issue i JOIN hhc_web.bulletin_version v ON v.issue_id=i.id AND v.series=$2 AND v.locale=$3 WHERE i.id=$1 FOR UPDATE OF i,v`, issue, input.Series, input.Locale).Scan(&canonical, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return bulletins.Workflow{}, bulletins.ErrNotFound
	}
	if err != nil {
		return bulletins.Workflow{}, err
	}
	if canonical != expected {
		return bulletins.Workflow{}, bulletins.ErrPrecondition
	}
	if input.Series == "general" && input.Locale == "zh-Hant" && (enabled || input.OnlinePublication != "") {
		if err := requireBulletinCutoverOpen(ctx, tx); err != nil {
			return bulletins.Workflow{}, err
		}
	}
	if input.PreserveHistoricalReading {
		if enabled || input.Series != "general" || input.Locale != "zh-Hans" || input.NotifySubscribers || input.OnlinePublication != "" || input.OnlineVersion != nil || input.VerifiedHistory != nil {
			return bulletins.Workflow{}, bulletins.ErrInvalid
		}
	} else if input.Series == "general" && input.Locale == "zh-Hans" {
		if err = rejectUnboundHansPDF(ctx, tx, issue); err != nil {
			return bulletins.Workflow{}, err
		}
		privateImport, e := privateHansImport(ctx, tx, issue)
		if e != nil {
			return bulletins.Workflow{}, e
		}
		if privateImport {
			if _, e = hansPDFRequest(ctx, actor); e != nil {
				return bulletins.Workflow{}, e
			}
			if r.auditOutbox == nil || enabled || input.NotifySubscribers || input.OnlinePublication != "" || input.OnlineVersion != nil || input.VerifiedHistory != nil {
				return bulletins.Workflow{}, bulletins.ErrConflict
			}
			if e = verifyPrivateImportPDF(ctx, tx, issue, expected-1, actor); e != nil {
				return bulletins.Workflow{}, e
			}
		}
	}
	if enabled && input.OnlinePublication == "" {
		return bulletins.Workflow{}, bulletins.ErrAutomaticPublicationActive
	}
	if proof := input.VerifiedHistory; proof != nil {
		if expected != 2 || input.Series != "general" || input.Locale != "zh-Hant" || input.NotifySubscribers || input.OnlinePublication != "" || proof.AssetID == "" {
			return bulletins.Workflow{}, bulletins.ErrInvalid
		}
		// Persist the verified original only if the locked draft is still the exact reviewed issue.
		if err = productAffected(tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_version v
 SET verified_pdf_asset_id=v.pdf_asset_id,pdf_sha256=$3
 FROM hhc_web.bulletin_issue i WHERE i.id=$1 AND v.issue_id=i.id
 AND v.series='general' AND v.locale='zh-Hant' AND v.pdf_asset_id=$2
 AND i.issue_number=$4 AND i.issue_number BETWEEN 1 AND 1738 AND i.issue_date::text=$5
 AND i.status='draft' AND v.status='draft' AND $3::text ~ '^[0-9a-f]{64}$'
 AND (v.pdf_sha256='' OR v.pdf_sha256=$3)`, issue, proof.AssetID, proof.SHA, proof.Number, proof.Date)); err != nil {
			return bulletins.Workflow{}, err
		}
	}
	if enabled && input.OnlinePublication == "continue_automatic" {
		if err = r.preflightEarlyBulletinPDF(ctx, tx, issue, input.Series, input.Locale); err != nil {
			return bulletins.Workflow{}, err
		}
	}
	var completed *bulletins.Workflow
	outcome := "absent"
	if enabled {
		outcome = "preserved"
	}
	if input.OnlinePublication == "pdf_only" {
		var online int64
		var doc string
		err = tx.QueryRowContext(ctx, `SELECT id::text,version FROM hhc_web.online_bulletin_document WHERE issue_id=$1 AND series=$2 AND content_locale=$3 FOR UPDATE`, issue, input.Series, input.Locale).Scan(&doc, &online)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return bulletins.Workflow{}, err
		}
		if online != *input.OnlineVersion {
			return bulletins.Workflow{}, bulletins.ErrPrecondition
		}
		completed, err = completedPublishedBulletinPDF(ctx, tx, issue, input.Series, input.Locale)
		if err != nil {
			return bulletins.Workflow{}, err
		}
		// A completed publication needs only a deliberate plan change. Disabled
		// authority is already terminal/absent; do not invent another cancellation.
		if completed == nil || enabled {
			if err = r.setAutomaticBulletinIntentReason(ctx, tx, issue, input.Series, input.Locale, false, false, actor, now, "pdf_only"); err != nil {
				return bulletins.Workflow{}, err
			}
		}
		if completed != nil && enabled {
			if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_issue SET version=version+1,updated_by=$2,updated_at=$3 WHERE id=$1`, issue, actor, now); err != nil {
				return bulletins.Workflow{}, err
			}
			var editionID string
			if err = tx.QueryRowContext(ctx, `UPDATE hhc_web.bulletin_version SET version=version+1,updated_by=$4,updated_at=$5 WHERE issue_id=$1 AND series=$2 AND locale=$3 RETURNING id::text`, issue, input.Series, input.Locale, actor, now).Scan(&editionID); err != nil {
				return bulletins.Workflow{}, err
			}
			if err = r.enqueueBulletinAudit(ctx, tx, "cms.bulletin.version.update", editionID, actor, now); err != nil {
				return bulletins.Workflow{}, err
			}
		}
		if enabled {
			outcome = "cancelled"
		}
		if err = tx.QueryRowContext(ctx, `SELECT version FROM hhc_web.bulletin_issue WHERE id=$1`, issue).Scan(&canonical); err != nil {
			return bulletins.Workflow{}, err
		}
	}
	var workflow bulletins.Workflow
	if completed != nil {
		workflow = *completed
	} else {
		workflow, err = r.startBulletinPublishTx(ctx, tx, issue, input.Series, input.Locale, canonical, input.NotifySubscribers, actor, now)
		if err != nil {
			return workflow, err
		}
	}
	if input.PreserveHistoricalReading {
		if err = publishHansPDFCarry(ctx, tx, issue, expected, workflow, actor, now); err != nil {
			return bulletins.Workflow{}, err
		}
	}
	// Legacy response remains readable; known terminal history never implies an
	// active grant. The request itself cannot turn disabled authority on.
	if r.explicitOnlinePublication {
		disposition, err := loadBulletinDisposition(ctx, tx, issue, input.Series, input.Locale)
		if err != nil {
			return workflow, err
		}
		if disposition != nil && disposition.Status != "authorized" && disposition.Status != "running" && outcome != "cancelled" {
			outcome = "terminal"
		}
		workflow.OnlinePublication = &bulletins.OnlinePublicationOutcome{Outcome: outcome, Disposition: disposition}
	}
	return workflow, tx.Commit()
}

// Reuse only a real completed workflow which produced the current published PDF.
// The caller holds i/v/d and has checked both CAS values. No workflow/outbox lock
// is needed for terminal evidence; all publication writers serialize through i/v.
func completedPublishedBulletinPDF(ctx context.Context, tx *sql.Tx, issue, series, locale string) (*bulletins.Workflow, error) {
	var issueStatus, versionStatus string
	if err := tx.QueryRowContext(ctx, `SELECT i.status,v.status FROM hhc_web.bulletin_issue i JOIN hhc_web.bulletin_version v ON v.issue_id=i.id AND v.series=$2 AND v.locale=$3 WHERE i.id=$1`, issue, series, locale).Scan(&issueStatus, &versionStatus); err != nil {
		return nil, err
	}
	if versionStatus != "published" {
		return nil, nil
	}
	if issueStatus == "publishing" || issueStatus == "unpublishing" {
		return nil, bulletins.ErrConflict
	}
	var workflow bulletins.Workflow
	err := tx.QueryRowContext(ctx, `SELECT w.id::text,w.status,w.aggregate_version,w.created_at
 FROM hhc_web.bulletin_version v JOIN hhc_web.bulletin_published_version p ON p.issue_id=v.issue_id AND p.series=v.series AND p.locale=v.locale
 JOIN hhc_web.publication_workflow w ON w.resource_id=p.issue_id AND w.resource_type='bulletin' AND w.workflow_type='bulletin_publish' AND w.series=p.series AND w.locale=p.locale AND w.asset_id=p.asset_id AND w.aggregate_version=p.version AND w.status='completed'
 WHERE v.issue_id=$1 AND v.series=$2 AND v.locale=$3 AND p.asset_id=v.pdf_asset_id AND p.title=v.title AND p.subtitle=v.subtitle`, issue, series, locale).Scan(&workflow.ID, &workflow.Status, &workflow.AggregateVersion, &workflow.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, bulletins.ErrConflict
	}
	if err != nil {
		return nil, err
	}
	return &workflow, nil
}

// Called with the issue locked. An ordinary PDF write must not invalidate a
// published historical pair or replace an in-flight supplemental original.
func rejectUnboundHansPDF(ctx context.Context, tx *sql.Tx, issue string) error {
	var protected bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (
 SELECT FROM hhc_web.bulletin_hans_pdf_carry WHERE issue_id=$1 AND phase='attach'
 AND NOT EXISTS (SELECT FROM hhc_web.bulletin_hans_pdf_carry WHERE issue_id=$1 AND phase='publish')
 ) OR EXISTS (
 SELECT FROM hhc_web.online_bulletin_document d
 JOIN hhc_web.bulletin_history_current h ON h.document_id=d.id
 WHERE d.issue_id=$1 AND d.series='general')`, issue).Scan(&protected)
	if err != nil {
		return err
	}
	if protected {
		return bulletins.ErrConflict
	}
	return nil
}
