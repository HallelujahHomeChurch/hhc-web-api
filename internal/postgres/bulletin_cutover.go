package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
)

// Claims and intake hold the shared row lock for their transaction. Once pause
// commits, no bridge transaction can start another job or automated publication.
// Previously claimed jobs retain their original lease and may record the result.
const bulletinCutoverOpenSQL = `SELECT NOT paused AND recognition_protocol=$1 AND update_protocol=$2 AND (writer_release IS NULL OR writer_release=$3)
 FROM hhc_web.bulletin_cutover WHERE singleton FOR SHARE SKIP LOCKED`

func bulletinCutoverOpen(ctx context.Context, tx *sql.Tx) (bool, error) {
	var open bool
	err := tx.QueryRowContext(ctx, bulletinCutoverOpenSQL, onlinebulletins.RecognitionProtocolSHA256(), onlinebulletins.UpdateProtocolSHA256(), os.Getenv("RELEASE")).Scan(&open)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return open, err
}

func requireBulletinCutoverOpen(ctx context.Context, tx *sql.Tx) error {
	open, err := bulletinCutoverOpen(ctx, tx)
	if err != nil {
		return err
	}
	if !open {
		return bulletins.ErrOnlinePublicationUnavailable
	}
	return nil
}

// Only this pipeline's outbox operations are paused. Already authorized
// notification commands and independent manual PDF work keep their normal path.
const bulletinCutoverEvent = `(event_type IN ('bulletin.online.ensure_extraction','bulletin.online.wake','bulletin.online.learn','bulletin.online.publish_simplified')
 OR event_type='bulletin.publish.ensure_asset' AND (
 EXISTS(SELECT FROM hhc_web.bulletin_independent_release b WHERE b.pdf_workflow_id::text=payload_json->>'workflowId')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_update_job u WHERE u.pdf_workflow_id::text=payload_json->>'workflowId')))`

type BulletinCutoverRelease struct {
	API            string `json:"api"`
	Extractor      string `json:"extractor"`
	Recognition    string `json:"recognition"`
	Update         string `json:"update"`
	RuntimeRelease string `json:"runtimeRelease,omitempty"`
}

var cutoverImage = regexp.MustCompile(`^[a-zA-Z0-9./_-]+@sha256:[a-f0-9]{64}$`)
var cutoverRuntimeRelease = regexp.MustCompile(`^[a-f0-9]{40}$`)
var cutoverHash = regexp.MustCompile(`^[a-f0-9]{64}$`)

func NewBulletinCutoverRelease(api, extractor, runtimeRelease string) BulletinCutoverRelease {
	return BulletinCutoverRelease{API: api, Extractor: extractor, Recognition: onlinebulletins.RecognitionProtocolSHA256(), Update: onlinebulletins.UpdateProtocolSHA256(), RuntimeRelease: runtimeRelease}
}

func (r BulletinCutoverRelease) valid() bool {
	return cutoverImage.MatchString(r.API) && cutoverImage.MatchString(r.Extractor) && r.API != r.Extractor && cutoverHash.MatchString(r.Recognition) && cutoverHash.MatchString(r.Update) && (r.RuntimeRelease == "" || cutoverRuntimeRelease.MatchString(r.RuntimeRelease))
}

func (r BulletinCutoverRelease) imagesMatch(other BulletinCutoverRelease) bool {
	return r.API == other.API && r.Extractor == other.Extractor
}

type bulletinCutoverState struct {
	paused                    bool
	recognition, update       string
	active, pending, fallback *BulletinCutoverRelease
	generation                string
	capture                   *BulletinCutoverCapture
	rollbackStarted           bool
	changedAt                 time.Time
}

func loadBulletinCutover(ctx context.Context, tx *sql.Tx) (bulletinCutoverState, error) {
	var s bulletinCutoverState
	var active, pending, fallback, capture []byte
	err := tx.QueryRowContext(ctx, `SELECT paused,recognition_protocol,update_protocol,active_release,pending_release,fallback_release,COALESCE(generation,''),capture,rollback_started,changed_at
 FROM hhc_web.bulletin_cutover WHERE singleton FOR UPDATE`).Scan(&s.paused, &s.recognition, &s.update, &active, &pending, &fallback, &s.generation, &capture, &s.rollbackStarted, &s.changedAt)
	if err != nil {
		return s, err
	}
	for i, raw := range [][]byte{active, pending, fallback} {
		if len(raw) == 0 {
			continue
		}
		var release BulletinCutoverRelease
		if json.Unmarshal(raw, &release) != nil || !release.valid() {
			return s, errors.New("invalid bulletin cutover record")
		}
		switch i {
		case 0:
			s.active = &release
		case 1:
			s.pending = &release
		case 2:
			s.fallback = &release
		}
	}
	if len(capture) > 0 && !s.paused {
		// A completed generation retains historical capture JSON. Its old
		// recovery shape is not authority for a later transition.
		var completed bool
		if s.active == nil || s.rollbackStarted || s.generation == "" || tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.bulletin_cutover_generation WHERE generation=$1 AND completed_action IN ('activate','rollback')) AND last_proof IS NOT NULL FROM hhc_web.bulletin_cutover WHERE singleton`, s.generation).Scan(&completed) != nil || !completed {
			return s, errors.New("unproven completed bulletin transition")
		}
		return s, nil
	}
	if len(capture) > 0 {
		var saved BulletinCutoverCapture
		if json.Unmarshal(capture, &saved) != nil || !saved.valid() {
			return s, errors.New("invalid bulletin predecessor capture")
		}
		s.capture = &saved
	}
	return s, nil
}

// Prepare is replayable for the same candidate and retains the prior compatible
// pair. Initial introduction is same-protocol only; old binaries are retired
// by the deployment inventory before the first protected pair can open.
func PrepareBulletinDeployment(ctx context.Context, db *sql.DB, target, observed BulletinCutoverRelease, generation string, capture BulletinCutoverCapture) error {
	return prepareBulletinCutover(ctx, db, target, observed, generation, capture, initialWriterFence)
}

func prepareBulletinCutover(ctx context.Context, db *sql.DB, target, observed BulletinCutoverRelease, generation string, capture BulletinCutoverCapture, fence func(context.Context, *sql.Tx, bool) error) error {
	if !target.valid() || !observed.valid() || !cutoverGeneration.MatchString(generation) || !capture.valid() || !capture.Recovery.valid() || !cutoverRevision.MatchString(capture.CandidateRevision) || !cutoverRuntimeRelease.MatchString(target.RuntimeRelease) {
		return errors.New("invalid bulletin cutover images")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return err
	}
	if s.paused {
		if s.rollbackStarted || s.capture == nil || !s.capture.Recovery.valid() || s.pending == nil || s.fallback == nil {
			return errors.New("different bulletin cutover is pending")
		}
		same := s.generation == generation && *s.pending == target
		takeover := !same && capture.TakeoverFrom == s.generation && compatibleBulletinRepair(s, target) &&
			s.fallback.imagesMatch(observed) && s.fallback.RuntimeRelease == observed.RuntimeRelease &&
			capture.Revision == s.capture.Revision && capture.Observed.matches(s)
		if !same && !takeover || same && capture.Observed != nil && !capture.Observed.matches(s) || same && (observed.API != s.fallback.API && observed.API != target.API || observed.Extractor != s.fallback.Extractor && observed.Extractor != target.Extractor) {
			return errors.New("different bulletin cutover is pending")
		}
		if s.active == nil && fence != nil {
			if err = fence(ctx, tx, true); err != nil {
				return err
			}
		}
		s.capture.Attempts = priorBulletinAttempts(s)
		if takeover {
			receipt, err := tx.ExecContext(ctx, `INSERT INTO hhc_web.bulletin_cutover_generation(generation) VALUES($1) ON CONFLICT DO NOTHING`, generation)
			if err != nil {
				return err
			}
			if n, err := receipt.RowsAffected(); err != nil || n != 1 {
				return errors.New("bulletin transition generation already used")
			}
			previous, err := tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover_generation SET superseded_by=$2,attempts=$3 WHERE generation=$1 AND completed_action IS NULL AND superseded_by IS NULL`, s.generation, generation, mustJSON(s.capture.Attempts))
			if err != nil {
				return err
			}
			if n, err := previous.RowsAffected(); err != nil || n != 1 {
				return errors.New("pending bulletin generation receipt unavailable")
			}
		}
		s.capture.Inventory = s.capture.Inventory.merge(capture.Inventory)
		found := false
		for _, attempt := range s.capture.Attempts {
			if attempt.Revision == capture.CandidateRevision {
				if attempt.Generation != generation || attempt.Release != target {
					return errors.New("candidate revision identity already used")
				}
				found = true
			}
		}
		if !found {
			s.capture.Attempts = append(s.capture.Attempts, BulletinCutoverAttempt{Generation: generation, Revision: capture.CandidateRevision, Release: target})
		}
		s.capture.CandidateRevision = capture.CandidateRevision
		if !s.capture.valid() {
			return errors.New("bulletin inventory or attempt history exceeds capture bounds")
		}
		if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover_generation SET attempts=$2 WHERE generation=$1`, generation, mustJSON(s.capture.Attempts)); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET pending_release=$1,generation=$2,capture=$3,changed_at=now() WHERE singleton`, mustJSON(target), generation, mustJSON(s.capture)); err != nil {
			return err
		}
		return tx.Commit()
	}
	result, err := tx.ExecContext(ctx, `INSERT INTO hhc_web.bulletin_cutover_generation(generation) VALUES($1) ON CONFLICT DO NOTHING`, generation)
	if err != nil {
		return err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return errors.New("bulletin transition generation already used")
	}
	fallback := observed
	fallback.Recognition, fallback.Update = s.recognition, s.update
	if s.active != nil {
		if !s.active.imagesMatch(observed) || s.active.RuntimeRelease != "" && s.active.RuntimeRelease != observed.RuntimeRelease {
			return errors.New("deployed pair is not the protected bulletin release")
		}
		fallback = *s.active
	} else if target.Recognition != s.recognition || target.Update != s.update {
		return errors.New("install the same-protocol bulletin bridge first")
	}
	if s.active == nil && fence != nil {
		if err = fence(ctx, tx, true); err != nil {
			return err
		}
	}
	capture.Attempts = []BulletinCutoverAttempt{{Generation: generation, Revision: capture.CandidateRevision, Release: target}}
	capture.TakeoverFrom = ""
	if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover_generation SET attempts=$2 WHERE generation=$1`, generation, mustJSON(capture.Attempts)); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET paused=true,pending_release=$1,fallback_release=$2,generation=$3,capture=$4,rollback_started=false,changed_at=now() WHERE singleton`, mustJSON(target), mustJSON(fallback), generation, mustJSON(capture))
	if err != nil {
		return err
	}
	return tx.Commit()
}

// The deployment owner supplies a positive inventory, not a lease-expiry timer.
type BulletinCutoverProof struct {
	Generation       string                     `json:"generation"`
	CommandTarget    BulletinCutoverRelease     `json:"commandTarget"`
	CommandPrevious  BulletinCutoverRelease     `json:"commandPrevious"`
	StartedAt        time.Time                  `json:"startedAt"`
	ObservedAt       time.Time                  `json:"observedAt"`
	TriggerType      string                     `json:"triggerType"`
	MaxExecutions    int                        `json:"maxExecutions"`
	Parallelism      int                        `json:"parallelism"`
	Queue            string                     `json:"queue"`
	WakeExecution    string                     `json:"wakeExecution"`
	RollbackVerified bool                       `json:"rollbackVerified"`
	API              string                     `json:"api"`
	Extractor        string                     `json:"extractor"`
	Revision         string                     `json:"revision"`
	RuntimeRelease   string                     `json:"runtimeRelease,omitempty"`
	ScheduleCron     string                     `json:"scheduleCron,omitempty"`
	APIRevisions     []BulletinCutoverRevision  `json:"apiRevisions"`
	Executions       []BulletinCutoverExecution `json:"executions"`
}
type BulletinCutoverRevision struct {
	Name     string `json:"name"`
	Image    string `json:"image"`
	Active   *bool  `json:"active"`
	Replicas *int   `json:"replicas"`
}
type BulletinCutoverExecution struct {
	Name   string `json:"name"`
	Image  string `json:"image"`
	Status string `json:"status"`
}

func (p BulletinCutoverProof) matches(release BulletinCutoverRelease, capture BulletinCutoverCapture, rollback bool) bool {
	expected := capture.Inventory
	revision := capture.CandidateRevision
	if rollback {
		revision = capture.RollbackRevision
	}
	eventOK := p.TriggerType == "Event" && p.MaxExecutions == 1 && p.Parallelism == 1 && p.Queue == "bulletin-extraction"

	if p.API != release.API || p.Extractor != release.Extractor || p.Revision == "" || p.Revision != revision || release.RuntimeRelease != "" && p.RuntimeRelease != release.RuntimeRelease || len(p.APIRevisions) == 0 || len(p.Executions) == 0 ||
		!eventOK || !expected.valid() {
		return false
	}
	revisions := map[string]bool{}
	found := false
	for _, revision := range p.APIRevisions {
		if revision.Name == "" || revisions[revision.Name] || revision.Image == "" || revision.Active == nil || revision.Replicas == nil || *revision.Replicas < 0 {
			return false
		}
		revisions[revision.Name] = true
		if revision.Name == p.Revision {
			if !*revision.Active || revision.Image != release.API || *revision.Replicas < 1 {
				return false
			}
			found = true
		} else if *revision.Active || *revision.Replicas != 0 {
			return false
		}
	}
	for _, name := range expected.RetiredRevisions {
		if name == p.Revision {
			return false
		}
	}
	for _, name := range expected.Revisions {
		if !revisions[name] && !slices.Contains(expected.RetiredRevisions, name) {
			return false
		}
	}
	executions := map[string]bool{}
	wake := false
	for _, execution := range p.Executions {
		if execution.Name == "" {
			return false
		}
		if _, exists := executions[execution.Name]; exists {
			return false
		}
		terminal := terminalCutoverExecution(execution.Status)
		executions[execution.Name] = terminal
		if !terminal {
			switch execution.Status {
			case "Running", "Processing", "Pending":
				if execution.Image != release.Extractor {
					return false
				}
			default:
				return false
			}
		}
		if execution.Name == p.WakeExecution && execution.Status == "Succeeded" && execution.Image == release.Extractor {
			wake = true
		}
	}
	for _, name := range expected.TerminalExecutions {
		if terminal, present := executions[name]; present && !terminal {
			return false
		}
	}
	for _, name := range expected.Executions {
		if !executions[name] && !slices.Contains(expected.TerminalExecutions, name) {
			return false
		}
	}
	return found && (rollback || wake)
}

// Restoring an unprotected predecessor would enable it to bypass the
// paused gate. Only a previously verified protected pair may roll back.
func CheckBulletinCutoverRollback(ctx context.Context, db *sql.DB, candidate, previous BulletinCutoverRelease, generation string, inventory BulletinCutoverInventory, revision string) error {
	if !inventory.valid() || !cutoverRevision.MatchString(revision) {
		return errors.New("rollback inventory unavailable")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return err
	}
	if !s.paused || s.generation != generation || s.pending == nil || *s.pending != candidate || s.capture == nil || !s.capture.Recovery.valid() || s.fallback == nil || !s.fallback.imagesMatch(previous) || s.active == nil || !cutoverRuntimeRelease.MatchString(s.active.RuntimeRelease) || *s.fallback != *s.active {
		return errors.New("bulletin rollback has no compatible paused predecessor")
	}
	s.capture.Inventory = s.capture.Inventory.merge(inventory)
	if !s.capture.Inventory.valid() {
		return errors.New("bulletin inventory exceeds capture bounds")
	}
	for _, name := range []string{s.capture.RollbackRevision, revision} {
		if name != "" && !slices.Contains(s.capture.RollbackRevisions, name) {
			s.capture.RollbackRevisions = append(s.capture.RollbackRevisions, name)
		}
	}
	s.capture.RollbackRevision = revision
	if !s.capture.valid() {
		return errors.New("bulletin rollback revision history exceeds capture bounds")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET rollback_started=true,capture=$1,changed_at=now() WHERE singleton`, mustJSON(s.capture)); err != nil {
		return err
	}
	return tx.Commit()
}

func validateBulletinFinish(s bulletinCutoverState, proof BulletinCutoverProof, rollback bool, now time.Time) (*BulletinCutoverRelease, error) {
	target := s.pending
	if rollback {
		target = s.fallback
	}
	if target == nil || s.capture == nil || !proof.fresh(s, now, rollback) || !proof.matches(*target, *s.capture, rollback) || s.pending == nil || proof.CommandTarget != *s.pending || s.fallback == nil || !s.fallback.imagesMatch(proof.CommandPrevious) || rollback && (s.active == nil || !cutoverRuntimeRelease.MatchString(s.active.RuntimeRelease) || *target != *s.active) {
		return nil, errors.New("bulletin execution inventory does not prove the current transition and required pair")
	}
	if !rollback && (s.capture.Recovery == nil || s.capture.Recovery.WatermarkRollbackPending || s.capture.Recovery.WatermarkRecoveryIdentity != nil) {
		return nil, errors.New("watermark recovery supersedes the forward bulletin proof")
	}
	if !rollback && !slices.ContainsFunc(s.capture.Attempts, func(attempt BulletinCutoverAttempt) bool {
		return attempt.Verified && !attempt.RecoveryStarted && attempt.Generation == s.generation && attempt.Revision == proof.Revision && attempt.Release == *target
	}) {
		return nil, errors.New("exact bulletin candidate was not verified")
	}
	return target, nil
}

// A positive terminal observation stays useful even when a later paid lease or
// queued-work check refuses opening. It cannot itself open or reset the gate.
func recordBulletinTerminalEvidence(ctx context.Context, db *sql.DB, proof BulletinCutoverProof, rollback bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return err
	}
	if !s.paused {
		return tx.Commit()
	}
	if _, err = validateBulletinFinish(s, proof, rollback, time.Now().UTC()); err != nil {
		return err
	}
	changed := false
	for _, revision := range proof.APIRevisions {
		if revision.Active != nil && !*revision.Active && revision.Replicas != nil && *revision.Replicas == 0 && slices.Contains(s.capture.Inventory.Revisions, revision.Name) && !slices.Contains(s.capture.Inventory.RetiredRevisions, revision.Name) {
			s.capture.Inventory.RetiredRevisions = append(s.capture.Inventory.RetiredRevisions, revision.Name)
			changed = true
		}
	}
	for _, execution := range proof.Executions {
		if terminalCutoverExecution(execution.Status) && slices.Contains(s.capture.Inventory.Executions, execution.Name) && !slices.Contains(s.capture.Inventory.TerminalExecutions, execution.Name) {
			s.capture.Inventory.TerminalExecutions = append(s.capture.Inventory.TerminalExecutions, execution.Name)
			changed = true
		}
	}
	if changed {
		if !s.capture.Inventory.valid() {
			return errors.New("bulletin terminal evidence exceeds capture bounds")
		}
		if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET capture=$1 WHERE singleton`, mustJSON(s.capture)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func FinishBulletinCutover(ctx context.Context, db *sql.DB, proof BulletinCutoverProof, rollback bool) error {
	if err := recordBulletinTerminalEvidence(ctx, db, proof, rollback); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if !s.paused {
		// Only the exact last receipt is idempotent, not a replay from a prior generation.
		var same bool
		action := "activate"
		if rollback {
			action = "rollback"
		}
		if s.generation == proof.Generation && tx.QueryRowContext(ctx, `SELECT COALESCE(last_proof=$1::jsonb,false) AND EXISTS(SELECT FROM hhc_web.bulletin_cutover_generation WHERE generation=$2 AND completed_action=$3) FROM hhc_web.bulletin_cutover WHERE singleton`, mustJSON(proof), proof.Generation, action).Scan(&same) == nil && same {
			return tx.Commit()
		}
		return errors.New("bulletin cutover is not paused")
	}
	target, err := validateBulletinFinish(s, proof, rollback, now)
	if err != nil {
		return err
	}
	if s.active == nil {
		if err = initialWriterFence(ctx, tx, false); err != nil {
			return err
		}
	}
	sameProtocol := target.Recognition == s.recognition && target.Update == s.update
	if sameProtocol {
		if err = recoverBulletinCutoverClaims(ctx, tx, s.generation, proof, now); err != nil {
			return err
		}
	}
	// Even expired claims may have made an ambiguous paid request. Do not
	// refund attempts, steal leases or replay work merely because an image changed.
	// A content-free wake is harmless to leave in flight: DB leases own the work.
	var inFlight bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.online_bulletin_extraction_job WHERE NOT superseded AND status='parsing')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_update_job WHERE status='planning')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_layout_job WHERE status='validating')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_conversion_job WHERE status='converting')
 OR EXISTS(SELECT FROM hhc_web.outbox_event WHERE status='processing' AND event_type<>'bulletin.online.wake' AND `+bulletinCutoverEvent+`)`).Scan(&inFlight)
	if err != nil {
		return err
	}
	if inFlight {
		return errors.New("bulletin in-flight claims require resolution before reopening")
	}
	var incompatible bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.online_bulletin_extraction_job WHERE NOT superseded AND status='queued' AND extractor_version NOT IN ($1,$2))
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_update_job u JOIN hhc_web.online_bulletin_extraction_job e ON e.id=u.extraction_job_id WHERE u.status='queued' AND (u.protocol_sha256<>$3 OR e.extractor_version<>$1))`,
		"azure-bulletin-v1-"+target.Recognition[:16], onlinebulletins.ExtractorVersion, target.Update).Scan(&incompatible)
	if err != nil {
		return err
	}
	if incompatible {
		return errors.New("incompatible queued bulletin work requires resolution")
	}
	if target.Recognition != s.recognition || target.Update != s.update {
		var oldWork bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.online_bulletin_extraction_job WHERE NOT superseded AND status='queued')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_update_job WHERE status='queued')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_layout_job WHERE status='queued')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_conversion_job WHERE status='queued')
 OR EXISTS(SELECT FROM hhc_web.bulletin_version WHERE series='general' AND locale='zh-Hant' AND auto_publish)
 OR EXISTS(SELECT FROM hhc_web.outbox_event WHERE status='pending' AND event_type<>'bulletin.online.wake' AND `+bulletinCutoverEvent+`)`).Scan(&oldWork)
		if err != nil {
			return err
		}
		if oldWork {
			return errors.New("old bulletin work remains executable; reopen the compatible pair for resolution")
		}
	}
	var active any = mustJSON(target)
	writerRelease := target.RuntimeRelease
	action := "activate"
	if rollback {
		action = "rollback"
	}
	receipt, err := tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover_generation SET completed_action=$2 WHERE generation=$1 AND completed_action IS NULL`, s.generation, action)
	if err != nil {
		return err
	}
	if count, err := receipt.RowsAffected(); err != nil || count != 1 {
		return errors.New("bulletin transition generation receipt unavailable")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET paused=false,recognition_protocol=$1,update_protocol=$2,
 active_release=$3,pending_release=NULL,fallback_release=NULL,last_proof=$4,rollback_started=false,writer_release=NULLIF($5,''),changed_at=now() WHERE singleton`, target.Recognition, target.Update, active, mustJSON(proof), writerRelease); err != nil {
		return err
	}
	// One content-free, durable wake per successful transition covers all queued
	// and delayed work even if the previous execution acknowledged the last wake.
	if err = enqueueOnlineBulletinWake(ctx, tx, platform.NewID(), time.Now().UTC()); err != nil {
		return fmt.Errorf("restore bulletin wake: %w", err)
	}
	return tx.Commit()
}

func RecordBulletinWatermarkStart(ctx context.Context, db *sql.DB, target BulletinCutoverRelease, generation, revision string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return err
	}
	if !s.paused || s.rollbackStarted || s.pending == nil || *s.pending != target || s.generation != generation || s.capture == nil || s.capture.CandidateRevision != revision || !s.capture.Recovery.valid() ||
		(s.capture.Recovery.WatermarkRollbackPending && s.capture.Recovery.WatermarkRollbackCandidate == revision || s.capture.Recovery.WatermarkRecoveryRevision == revision || candidateRecoveryStarted(s, revision)) {
		return errors.New("watermark deployment is not bound to a paused forward bulletin transition")
	}
	s.capture.Recovery.WatermarkStarted = true
	s.capture.Recovery.WatermarkForwardRevision = revision
	if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET capture=$1 WHERE singleton`, mustJSON(s.capture)); err != nil {
		return err
	}
	return tx.Commit()
}

func candidateRecoveryStarted(s bulletinCutoverState, revision string) bool {
	return slices.ContainsFunc(s.capture.Attempts, func(a BulletinCutoverAttempt) bool {
		return a.Generation == s.generation && a.Revision == revision && a.Release == *s.pending && a.RecoveryStarted
	})
}

// Recovery invalidates only the exact current candidate's forward authority,
// even when subsequent external evidence is unavailable or rejected.
func startBulletinRecovery(ctx context.Context, tx *sql.Tx, s *bulletinCutoverState, revision string) error {
	s.capture.Attempts = priorBulletinAttempts(*s)
	for i := range s.capture.Attempts {
		a := &s.capture.Attempts[i]
		if a.Generation != s.generation || a.Revision != revision || a.Release != *s.pending {
			continue
		}
		if a.RecoveryStarted {
			return nil
		}
		a.RecoveryStarted = true
		s.capture.Recovery.WatermarkForwardRevision = ""
		result, err := tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover_generation SET attempts=$2 WHERE generation=$1 AND completed_action IS NULL AND superseded_by IS NULL`, s.generation, mustJSON(s.capture.Attempts))
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("pending recovery generation receipt unavailable")
		}
		_, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET capture=$1,changed_at=now() WHERE singleton`, mustJSON(s.capture))
		return err
	}
	return errors.New("recovery candidate attempt receipt unavailable")
}

func RecordBulletinRecoveryStarted(ctx context.Context, db *sql.DB, target BulletinCutoverRelease, generation, revision string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return err
	}
	if !s.paused || s.pending == nil || *s.pending != target || s.generation != generation || s.capture == nil || s.capture.CandidateRevision != revision || !s.capture.Recovery.valid() {
		return errors.New("recovery does not belong to the pending bulletin candidate")
	}
	if err = startBulletinRecovery(ctx, tx, &s, revision); err != nil {
		return err
	}
	return tx.Commit()
}

// Pin the first verified recovery read before any recovery write. Takeovers
// retain the original identity; changed Job ownership requires fresh review.
func PinBulletinWatermarkRecovery(ctx context.Context, db *sql.DB, target BulletinCutoverRelease, generation, revision string, identity *BulletinWatermarkJobIdentity) error {
	if !identity.valid() {
		return errors.New("invalid watermark recovery Job identity")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return err
	}
	if !s.paused || s.pending == nil || *s.pending != target || s.generation != generation || s.capture == nil || s.capture.CandidateRevision != revision || !s.capture.Recovery.valid() || !s.capture.Recovery.WatermarkStarted {
		return errors.New("watermark recovery identity is not bound to the pending transition")
	}
	recovery := s.capture.Recovery
	if recovery.WatermarkRecoveryIdentity != nil && *recovery.WatermarkRecoveryIdentity != *identity {
		return errors.New("watermark recovery Job identity changed")
	}
	if err = startBulletinRecovery(ctx, tx, &s, revision); err != nil {
		return err
	}
	if recovery.WatermarkRecoveryIdentity != nil {
		return tx.Commit()
	}
	recovery.WatermarkRecoveryIdentity, recovery.WatermarkRecoveryRevision = identity, revision
	recovery.WatermarkForwardRevision = ""
	if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET capture=$1 WHERE singleton`, mustJSON(s.capture)); err != nil {
		return err
	}
	return tx.Commit()
}

// The exact recovery deployment identity survives a compatible takeover.
func AuthorizeBulletinWatermarkRollback(ctx context.Context, db *sql.DB, target BulletinCutoverRelease, generation, attempt, candidateRevision string, identity *BulletinWatermarkJobIdentity) error {
	if !recoveryAttempt.MatchString(attempt) || !identity.valid() {
		return errors.New("invalid watermark rollback attempt")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return err
	}
	if !s.paused || s.pending == nil || *s.pending != target || s.generation != generation || s.capture == nil || s.capture.CandidateRevision != candidateRevision || !s.capture.Recovery.valid() || !s.capture.Recovery.WatermarkStarted {
		return errors.New("watermark rollback is not bound to the pending bulletin transition")
	}
	recovery := s.capture.Recovery
	if !candidateRecoveryStarted(s, candidateRevision) || recovery.WatermarkRecoveryIdentity == nil || *recovery.WatermarkRecoveryIdentity != *identity {
		return errors.New("watermark rollback Job identity differs from recovery pin")
	}
	recovery.WatermarkRollbackPending = true
	recovery.WatermarkRollbackCandidate = candidateRevision
	recovery.WatermarkForwardRevision = ""
	if !slices.Contains(recovery.WatermarkRollbackAttempts, attempt) {
		recovery.WatermarkRollbackAttempts = append(recovery.WatermarkRollbackAttempts, attempt)
	}
	if !recovery.valid() {
		return errors.New("watermark rollback attempts exceed recovery bounds")
	}
	if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET capture=$1 WHERE singleton`, mustJSON(s.capture)); err != nil {
		return err
	}
	return tx.Commit()
}

// A subsequent forward deployment can supersede a prior watermark recovery
// only after the exact candidate's watermark cutover has been verified.
func ConfirmBulletinWatermarkForward(ctx context.Context, db *sql.DB, target BulletinCutoverRelease, generation, revision string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return err
	}
	if !s.paused || s.rollbackStarted || s.pending == nil || *s.pending != target || s.generation != generation || s.capture == nil || s.capture.CandidateRevision != revision || !s.capture.Recovery.valid() || !s.capture.Recovery.WatermarkStarted || s.capture.Recovery.WatermarkForwardRevision != revision || !slices.ContainsFunc(s.capture.Attempts, func(a BulletinCutoverAttempt) bool {
		return a.Verified && !a.RecoveryStarted && a.Generation == generation && a.Revision == revision && a.Release == target
	}) {
		return errors.New("watermark forward verification is not bound to the current verified candidate")
	}
	s.capture.Recovery.WatermarkRollbackPending = false
	s.capture.Recovery.WatermarkRecoveryIdentity = nil
	s.capture.Recovery.WatermarkRecoveryRevision = ""
	s.capture.Recovery.WatermarkForwardRevision = ""
	if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET capture=$1,changed_at=now() WHERE singleton`, mustJSON(s.capture)); err != nil {
		return err
	}
	return tx.Commit()
}

func RecordBulletinCandidateVerified(ctx context.Context, db *sql.DB, target BulletinCutoverRelease, generation, revision string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	s, err := loadBulletinCutover(ctx, tx)
	if err != nil {
		return err
	}
	if !s.paused || s.rollbackStarted || s.pending == nil || *s.pending != target || s.generation != generation || s.capture == nil || s.capture.CandidateRevision != revision {
		return errors.New("verified revision does not belong to current candidate")
	}
	s.capture.Attempts = priorBulletinAttempts(s)
	for i := range s.capture.Attempts {
		a := &s.capture.Attempts[i]
		if a.Generation == generation && a.Revision == revision && a.Release == target {
			if a.RecoveryStarted {
				return errors.New("recovery superseded the candidate verification")
			}
			a.Verified = true
			if !slices.Contains(s.capture.Inventory.Revisions, revision) {
				s.capture.Inventory.Revisions = append(s.capture.Inventory.Revisions, revision)
			}
			if !s.capture.valid() {
				return errors.New("verified bulletin revision exceeds capture bounds")
			}
			if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover_generation SET attempts=$2 WHERE generation=$1`, generation, mustJSON(s.capture.Attempts)); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE hhc_web.bulletin_cutover SET capture=$1 WHERE singleton`, mustJSON(s.capture)); err != nil {
				return err
			}
			return tx.Commit()
		}
	}
	return errors.New("candidate attempt receipt unavailable")
}
