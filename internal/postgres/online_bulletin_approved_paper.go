package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

func (r *Repository) importApprovedPaperLayout(ctx context.Context, issueID, series, locale string, input onlinebulletins.SaveDraftInput, actor string, now time.Time) (onlinebulletins.SavedDraft, error) {
	var result onlinebulletins.SavedDraft
	if series != "general" || locale != "zh-Hant" || input.Components != nil ||
		input.CanonicalVersion < 1 || input.OnlineVersion < 1 || actor == "" || now.IsZero() {
		return result, bulletins.ErrInvalid
	}
	doc, approved, baseRevision, ok := onlinebulletins.DecodeApprovedPaperLayout(input.ApprovedPaperLayout)
	if !ok || doc.IssueID != issueID {
		return result, bulletins.ErrInvalid
	}
	if err := r.validateBulletinAudit(ctx, actor); err != nil {
		return result, err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	if err := requireBulletinCutoverOpen(ctx, tx); err != nil {
		return onlinebulletins.SavedDraft{}, err
	}

	var canonical onlinebulletins.CanonicalMetadata
	var canonicalVersion int64
	var eligible bool
	err = tx.QueryRowContext(ctx, `
		SELECT d.id::text,d.version,i.version,i.issue_number,i.issue_date::text,v.title,v.subtitle,
		       (d.published_revision=$3 AND d.local_revision=d.published_revision AND d.incoming_revision IS NULL
		        AND v.status='published' AND NOT v.auto_publish AND NOT v.auto_notify
		        AND v.verified_pdf_asset_id=v.pdf_asset_id AND v.pdf_sha256=$2
		        AND p.asset_id=v.pdf_asset_id AND p.title=v.title AND p.subtitle=v.subtitle
		        AND NOT EXISTS (SELECT 1 FROM hhc_web.online_bulletin_extraction_job j
		                        WHERE j.document_id=d.id AND NOT j.superseded AND j.status IN ('queued','parsing'))) IS TRUE
		FROM hhc_web.online_bulletin_document d
		JOIN hhc_web.bulletin_issue i ON i.id=d.issue_id
		JOIN hhc_web.bulletin_version v ON v.issue_id=i.id AND v.series=d.series AND v.locale=d.content_locale
		JOIN hhc_web.bulletin_published_version p ON p.issue_id=i.id AND p.series=d.series AND p.locale=d.content_locale
		WHERE d.issue_id=$1 AND d.series='general' AND d.content_locale='zh-Hant'
		FOR UPDATE OF i,v,d`, issueID, doc.SourceAssetChecksum, baseRevision).Scan(
		&result.DocumentID, &result.Version, &canonicalVersion, &canonical.IssueNumber, &canonical.Date, &canonical.Title, &canonical.Subtitle, &eligible)
	if errors.Is(err, sql.ErrNoRows) {
		return result, bulletins.ErrNotFound
	}
	if err != nil {
		return result, err
	}
	if result.Version != input.OnlineVersion || canonicalVersion != input.CanonicalVersion || canonical != approved {
		return result, bulletins.ErrPrecondition
	}
	if !eligible {
		return result, bulletins.ErrConflict
	}
	result, err = writeOnlineLocal(ctx, tx, result, doc, nil, "approved-paper-layout-v12", canonical, actor, now)
	if err != nil {
		return result, err
	}
	if err := r.enqueueBulletinAudit(ctx, tx, "cms.bulletin.online.update", result.DocumentID, actor, now); err != nil {
		return result, err
	}
	return result, tx.Commit()
}
