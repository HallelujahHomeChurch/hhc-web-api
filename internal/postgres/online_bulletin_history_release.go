package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/google/uuid"
	"time"
)

type releaseSnapshot struct {
	ID, Hash, Proof, Checksum, Status string
	Version, Revision, Published      int64
	Pending                           bool
}

func releaseDocument(ctx context.Context, tx *sql.Tx, id, locale string) (releaseSnapshot, error) {
	var s releaseSnapshot
	err := tx.QueryRowContext(ctx, `SELECT d.id::text,d.version,coalesce(d.local_revision,0),coalesce(d.published_revision,0),d.draft_status,
 d.metadata_sync_pending OR d.incoming_revision IS NOT NULL,coalesce(r.content_hash,''),coalesce(r.layout_validation_hash,''),coalesce(r.source_asset_checksum,'')
 FROM hhc_web.online_bulletin_document d LEFT JOIN hhc_web.online_bulletin_revision r ON r.document_id=d.id AND r.revision=d.local_revision
 WHERE d.issue_id=$1 AND d.series='general' AND d.content_locale=$2 FOR UPDATE OF d`, id, locale).Scan(&s.ID, &s.Version, &s.Revision, &s.Published, &s.Status, &s.Pending, &s.Hash, &s.Proof, &s.Checksum)
	if errors.Is(err, sql.ErrNoRows) {
		return s, nil
	}
	return s, err
}

// The preview executes the same locked checks and transactional outbox writes
// as commit. Only commit leaves durable changes or work for another process.
func (r *Repository) HistoryRelease(ctx context.Context, id string, version int64, in onlinebulletins.HistoryReleaseInput, actor string, now time.Time) (onlinebulletins.HistoryReleaseResult, error) {
	var out onlinebulletins.HistoryReleaseResult
	if !in.Valid() || version < 1 || uuid.Validate(id) != nil || now.IsZero() {
		return out, bulletins.ErrInvalid
	}
	prov, ok := auditclient.ProvenanceFromContext(ctx)
	if !ok || r.auditOutbox == nil || prov.ActorType != "user" || prov.ActorID != actor || !auditclient.ValidActorRequest(actor, prov.RequestID) {
		return out, bulletins.ErrAuditUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err := requireBulletinCutoverOpen(ctx, tx); err != nil {
		return out, err
	}
	var number int
	var canonical int64
	var asset, checksum string
	if in.Action == "withdraw" {
		err = tx.QueryRowContext(ctx, `SELECT issue_number,version FROM hhc_web.bulletin_issue WHERE id=$1 AND issue_number BETWEEN 1 AND 1738 FOR UPDATE`, id).Scan(&number, &canonical)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT i.issue_number,i.version,v.pdf_asset_id,v.pdf_sha256`+historicalSourceSQL+` AND i.id=$1 FOR UPDATE OF i,v,p`, id).Scan(&number, &canonical, &asset, &checksum)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return out, bulletins.ErrConflict
	}
	if err != nil {
		return out, err
	}
	a, err := releaseDocument(ctx, tx, id, "zh-Hant")
	if err != nil {
		return out, err
	}
	b, err := releaseDocument(ctx, tx, id, "zh-Hans")
	if err != nil {
		return out, err
	}
	if canonical != in.CanonicalVersion || a.Version != version || b.Version != in.TargetVersion {
		return out, bulletins.ErrPrecondition
	}
	if in.Action != "withdraw" && (checksum != in.SourceChecksum || a.Checksum != checksum || a.Proof == "" || a.Pending || a.Status != "ready" || a.Published != 0 || b.Published != 0 || b.Pending) {
		return out, bulletins.ErrConflict
	}
	parts := []any{"history-release-1", id, number, canonical, actor, in.Action, in.SourceChecksum, asset, a, b, onlinebulletins.SimplifiedConverterVersion}
	var binding historyReviewBinding
	if in.Action == "review" {
		binding, err = r.checkHistoryReview(ctx, tx, a, b, in, id, asset)
		if err != nil {
			return out, err
		}
		parts = append(parts, in.Review, binding)
	}
	raw, err := json.Marshal(parts)
	if err != nil {
		return out, err
	}
	out = onlinebulletins.HistoryReleaseResult{Action: in.Action, DryRun: in.DryRun, PlanHash: fmt.Sprintf("%x", sha256.Sum256(raw)), SourceRevision: a.Revision, TargetRevision: b.Revision}
	if !in.DryRun && in.PlanHash != out.PlanHash {
		return out, bulletins.ErrPrecondition
	}
	switch in.Action {
	case "review":
		err = r.saveHistoryReview(ctx, tx, a, b, in, binding, asset, out.PlanHash, actor, prov.RequestID, now)
	case "convert":
		if b.Revision != 0 {
			return out, bulletins.ErrConflict
		}
		_, err = r.queueHistoricalConversionTx(ctx, tx, id, onlinebulletins.QueueSimplifiedInput{CanonicalVersion: canonical, SourceOnlineVersion: a.Version, SourceRevision: a.Revision, TargetOnlineVersion: b.Version}, actor, now)
	case "publish":
		if b.Status != "ready" || b.Checksum != checksum || b.Proof == "" {
			return out, bulletins.ErrConflict
		}
		if err = historicalPairDerivedTx(ctx, tx, a.ID, b.ID, a.Revision, b.Revision); err != nil {
			return out, err
		}
		for locale, s := range map[string]releaseSnapshot{"zh-Hant": a, "zh-Hans": b} {
			input := onlinebulletins.PublishInput{CanonicalVersion: canonical, OnlineVersion: s.Version, Revision: s.Revision}
			if _, err = r.publishScopedOnlineTx(ctx, tx, id, "general", locale, input, actor, now, nil, false, true); err != nil {
				return out, err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO hhc_web.bulletin_history_approval(document_id,revision,issue_number,issue_version,source_checksum,plan_checksum,approved_by,approved_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, s.ID, s.Revision, number, canonical, checksum, out.PlanHash, actor, now); err != nil {
				return out, err
			}
		}
		var n int
		err = tx.QueryRowContext(ctx, `SELECT count(*) FROM hhc_web.bulletin_history_current WHERE document_id IN ($1,$2)`, a.ID, b.ID).Scan(&n)
		if err == nil && n != 2 {
			return out, bulletins.ErrConflict
		}
	case "withdraw":
		out.SourceRevision, out.TargetRevision = a.Published, b.Published
		var res sql.Result
		res, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_history_approval SET revoked_at=$1 WHERE source_checksum=$2 AND revoked_at IS NULL AND ((document_id=$3 AND revision=$4) OR (document_id=$5 AND revision=$6))`, now, in.SourceChecksum, a.ID, a.Published, b.ID, b.Published)
		if err != nil {
			return out, err
		}
		if n, e := res.RowsAffected(); e != nil || n != 2 {
			return out, bulletins.ErrConflict
		}
		for _, s := range []releaseSnapshot{a, b} {
			if err = r.clearOnlinePublication(ctx, tx, s.ID, actor, now); err != nil {
				return out, err
			}
		}
	}
	if err != nil {
		return out, err
	}
	if in.DryRun {
		return out, tx.Rollback()
	}
	return out, tx.Commit()
}
