package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
)

func fixtureCutoverRelease(ch string) BulletinCutoverRelease {
	return NewBulletinCutoverRelease("fixture/api@sha256:"+strings.Repeat(ch, 64), "fixture/extractor@sha256:"+strings.Repeat(ch, 64), strings.Repeat("f", 40))
}

func fixtureCutoverProof(r BulletinCutoverRelease) BulletinCutoverProof {
	active, inactive := true, false
	one, zero := 1, 0
	return BulletinCutoverProof{API: r.API, Extractor: r.Extractor, Revision: "current", RuntimeRelease: r.RuntimeRelease, TriggerType: "Event", MaxExecutions: 1, Parallelism: 1, Queue: "bulletin-extraction", WakeExecution: "wake",
		APIRevisions: []BulletinCutoverRevision{{Name: "current", Image: r.API, Active: &active, Replicas: &one}, {Name: "old", Image: "fixture/api:old", Active: &inactive, Replicas: &zero}},
		Executions:   []BulletinCutoverExecution{{Name: "old-execution", Image: "fixture/extractor:old", Status: "Succeeded"}, {Name: "wake", Image: r.Extractor, Status: "Succeeded"}, {Name: "target-running", Image: r.Extractor, Status: "Running"}}}
}
func fixtureInventory() BulletinCutoverInventory {
	return BulletinCutoverInventory{Revisions: []string{"old"}, Executions: []string{"old-execution"}}
}
func fixtureCapture(r BulletinCutoverRelease) BulletinCutoverCapture {
	return BulletinCutoverCapture{Revision: "old", CandidateRevision: "current", Inventory: fixtureInventory(), Recovery: fixtureRecovery(r), Snapshot: json.RawMessage(fmt.Sprintf(`{"id":"/fixture/job","identity":{},"properties":{"configuration":{"secrets":[]},"template":{"containers":[{"image":%q,"env":[]}]}}}`, r.Extractor))}
}
func fixtureRecovery(r BulletinCutoverRelease) *BulletinCutoverRecovery {
	return &BulletinCutoverRecovery{Settings: map[string]string{
		"CMS_LOCATIONS_ENABLED": "false", "CMS_LOCATIONS_PREVIOUS_ENABLED": "false", "CMS_LOCATIONS_VERSION": "", "CMS_LOCATIONS_PREVIOUS_VERSION": "",
		"CMS_PRIVATE_SERVICE_VERSIONS": "{}", "CMS_PRIVATE_SERVICE_PREVIOUS_VERSIONS": "{}", "CMS_DAPR_ENABLED": "true", "CMS_DAPR_PREVIOUS_ENABLED": "true",
		"PREVIOUS_WORKER_REVISION": "", "PREVIOUS_WORKER_IMAGE_REF": "", "PREVIOUS_WATERMARK_JOB_IMAGE_REF": r.API, "PREVIOUS_WATERMARK_JOB_RELEASE": strings.Repeat("f", 40),
		"BULLETIN_WORKER_IDENTITY_ENABLED": "false", "BULLETIN_WORKER_ASSET_AUTH": "dapr", "BULLETIN_WATERMARK_PRIVACY_VERSION": "fixture", "RUNTIME_CPU": "0.5", "RUNTIME_MEMORY": "1Gi",
		"BULLETIN_EXTRACTOR_ASSET_AUDIENCE": "api://fixture", "PDF_ROUTE_CHANGED": "false",
	}}
}
func prepareFixture(ctx context.Context, db *sql.DB, target, observed BulletinCutoverRelease) error {
	var paused bool
	var generation string
	if err := db.QueryRow(`SELECT paused,COALESCE(generation,'') FROM hhc_web.bulletin_cutover WHERE singleton`).Scan(&paused, &generation); err != nil {
		return err
	}
	if !paused {
		generation = platform.NewID()
	}
	if err := prepareLegacyTransition(ctx, db, target, observed, generation, fixtureCapture(observed)); err != nil {
		return err
	}
	return RecordBulletinCandidateVerified(ctx, db, target, generation, fixtureCapture(observed).CandidateRevision)
}
func rollbackFixture(ctx context.Context, db *sql.DB, prior BulletinCutoverRelease) error {
	var generation string
	var raw []byte
	if err := db.QueryRow(`SELECT COALESCE(generation,''),pending_release FROM hhc_web.bulletin_cutover WHERE singleton`).Scan(&generation, &raw); err != nil {
		return err
	}
	var target BulletinCutoverRelease
	if err := json.Unmarshal(raw, &target); err != nil {
		return err
	}
	return CheckBulletinCutoverRollback(ctx, db, target, prior, generation, fixtureInventory(), "current")
}
func bindFixtureProof(ctx context.Context, db *sql.DB, proof BulletinCutoverProof, rollback bool) (BulletinCutoverProof, error) {
	var target, previous []byte
	if err := db.QueryRow(`SELECT COALESCE(generation,''),pending_release,fallback_release FROM hhc_web.bulletin_cutover WHERE singleton`).Scan(&proof.Generation, &target, &previous); err != nil {
		return proof, err
	}
	if err := json.Unmarshal(target, &proof.CommandTarget); err != nil {
		return proof, err
	}
	if err := json.Unmarshal(previous, &proof.CommandPrevious); err != nil {
		return proof, err
	}
	proof.StartedAt = time.Now().UTC()
	proof.ObservedAt = time.Now().UTC()
	proof.RollbackVerified = rollback
	return proof, nil
}
func finishFixture(ctx context.Context, db *sql.DB, proof BulletinCutoverProof, rollback bool) error {
	if proof.Generation == "" {
		bound, err := bindFixtureProof(ctx, db, proof, rollback)
		if err != nil {
			return err
		}
		proof = bound
	}
	return FinishBulletinCutover(ctx, db, proof, rollback)
}

func cleanCutoverFixture(t *testing.T, db *sql.DB) {
	t.Helper()
	t.Setenv("RELEASE", strings.Repeat("f", 40))
	t.Cleanup(func() {
		if _, err := db.Exec(`UPDATE hhc_web.bulletin_cutover SET paused=false,recognition_protocol=$1,update_protocol=$2,active_release=NULL,pending_release=NULL,fallback_release=NULL,last_proof=NULL,generation=NULL,capture=NULL,rollback_started=false,writer_release=NULL WHERE singleton`, onlinebulletins.RecognitionProtocolSHA256(), onlinebulletins.UpdateProtocolSHA256()); err != nil {
			t.Error(err)
		}
	})
}

func TestBulletinCutoverClaimsOutboxAndDurableWake(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	now := time.Now().UTC()
	repo, job, _, _ := progressFixture(t)
	// progressFixture has a live lease from the unprotected predecessor.
	old, bridge := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	check(err)
	check(enqueueOnlineBulletinWake(ctx, tx, platform.NewID(), now.Add(-time.Minute)))
	check(tx.Commit())
	lastWake, found, err := repo.Claim(ctx, now, time.Minute)
	if err != nil || !found || lastWake.EventType != "bulletin.online.wake" {
		t.Fatal("missing in-flight wake", lastWake, err)
	}
	inFlightEnsure := platform.NewID()
	_, err = db.Exec(`INSERT INTO hhc_web.outbox_event(id,destination,event_type,aggregate_type,aggregate_id,aggregate_version,payload_json,idempotency_key,status,next_attempt_at,created_at,updated_at)
	VALUES($1::uuid,'hhc-web-api','bulletin.online.ensure_extraction','bulletin',$2,1,'{}',$1::text,'pending',$3,$3,$3)`, inFlightEnsure, job.Canonical.IssueID, now.Add(-time.Minute))
	check(err)
	claimed, found, err := repo.Claim(ctx, now, time.Minute)
	if err != nil || !found || claimed.ID != inFlightEnsure {
		t.Fatal("missing in-flight ensure", claimed, err)
	}
	check(prepareFixture(ctx, db, bridge, old))
	check(prepareFixture(ctx, db, bridge, old))
	if e, err := repo.ClaimOnlineBulletinExtraction(ctx, now.Add(time.Hour), onlinebulletins.RecognitionJobTimeout, 3); err != nil || e != nil {
		t.Fatal("claimed paused extraction", e, err)
	}
	if l, err := repo.ClaimOnlineBulletinLayout(ctx, now, time.Minute, 3); err != nil || l != nil {
		t.Fatal("claimed paused layout", l, err)
	}
	if u, err := repo.ClaimOnlineBulletinUpdate(ctx, now, onlinebulletins.UpdateJobTimeout, 3); err != nil || u != nil {
		t.Fatal("claimed paused update", u, err)
	}
	if c, err := repo.ClaimOnlineBulletinConversion(ctx, now, onlinebulletins.UpdateJobTimeout, 3); err != nil || c != nil {
		t.Fatal("claimed paused conversion", c, err)
	}
	if progressed, err := repo.AutoPublishNextRecognition(ctx, now); err != nil || progressed {
		t.Fatal("auto publish while paused", progressed, err)
	}
	if _, err := repo.QueueOnlineBulletinExtraction(ctx, job.Canonical.IssueID, onlinebulletins.QueueExtractionInput{CanonicalVersion: 1, OnlineVersion: 1, SourceAssetID: job.SourceAssetID, SourceChecksum: job.SourceAssetChecksum, Retry: true}, postgresBulletinAuditActor, now); !errors.Is(err, bulletins.ErrOnlinePublicationUnavailable) {
		t.Fatal("accepted paused intake", err)
	}
	if pending, err := repo.NextOnlineBulletinWork(ctx); err != nil || pending.IsZero() {
		t.Fatal("paused wake could be acknowledged", pending, err)
	}
	p := fixtureCutoverProof(bridge)
	if finishFixture(ctx, db, p, false) == nil {
		t.Fatal("live paid lease permitted activation")
	}
	var attempts int
	check(db.QueryRow(`SELECT attempts FROM hhc_web.online_bulletin_extraction_job WHERE id=$1`, job.ID).Scan(&attempts))
	if attempts != job.Attempts {
		t.Fatal("paused claim consumed attempts")
	}
	page, result := progressPage(t, job, 1, 4, nil)
	persistProgressCheckpoint(t, repo, job, page, result)
	check(repo.FailOnlineBulletinExtraction(ctx, job, onlinebulletins.RecognitionYield, now, 3))
	if finishFixture(ctx, db, p, false) == nil {
		t.Fatal("in-flight outbox permitted reopening")
	}
	check(repo.Complete(ctx, inFlightEnsure, now))
	check(repo.Complete(ctx, lastWake.ID, now))
	// Earliest wake and delayed ensure remain untouched, while unrelated events
	// are selected in the same relative order with their original retry counters.
	wake, ensure, unrelated1, unrelated2 := platform.NewID(), platform.NewID(), platform.NewID(), platform.NewID()
	for i, v := range []struct {
		id, kind string
		due      time.Time
		attempts int
	}{{wake, "bulletin.online.wake", now.Add(-3 * time.Minute), 2}, {ensure, "bulletin.online.ensure_extraction", now.Add(time.Hour), 1}, {unrelated1, "synthetic.other", now.Add(-2 * time.Minute), 4}, {unrelated2, "synthetic.other", now.Add(-time.Minute), 0}} {
		_, err := db.Exec(`INSERT INTO hhc_web.outbox_event(id,destination,event_type,aggregate_type,aggregate_id,aggregate_version,payload_json,idempotency_key,status,next_attempt_at,attempts,created_at,updated_at) VALUES($1::uuid,'synthetic',$2,'bulletin',$3,1,'{}',$1::text,'pending',$4,$5,$6,$6)`, v.id, v.kind, job.Canonical.IssueID, v.due, v.attempts, now.Add(time.Duration(i)*time.Millisecond))
		check(err)
	}
	// Another transition holds the gate row: unrelated work must not wait behind it.
	freezeTx, err := db.BeginTx(ctx, nil)
	check(err)
	defer freezeTx.Rollback()
	if _, err = freezeTx.Exec(`SELECT singleton FROM hhc_web.bulletin_cutover FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{unrelated1, unrelated2} {
		event, found, err := repo.Claim(ctx, now, time.Minute)
		if err != nil || !found || event.ID != id || event.Attempts != []int{5, 1}[i] {
			t.Fatal("shared outbox order or attempts changed", event, err)
		}
		check(repo.Complete(ctx, id, now))
	}
	check(freezeTx.Rollback())
	if _, found, err := repo.Claim(ctx, now, time.Minute); err != nil || found {
		t.Fatal("claimed paused wake", found, err)
	}
	// Invalid or missing execution records never reopen even when DB is quiet.
	bad := p
	bad.Executions = []BulletinCutoverExecution{{Image: old.Extractor, Status: "Running"}}
	if finishFixture(ctx, db, bad, false) == nil {
		t.Fatal("old Event execution accepted")
	}
	bad = fixtureCutoverProof(bridge)
	bad.APIRevisions[1].Replicas = bad.APIRevisions[0].Replicas
	if finishFixture(ctx, db, bad, false) == nil {
		t.Fatal("old API replica accepted")
	}
	p, err = bindFixtureProof(ctx, db, p, false)
	check(err)
	check(finishFixture(ctx, db, p, false))
	check(finishFixture(ctx, db, p, false))
	// Restart uses the persisted gate, and reopening emits exactly one additional wake.
	restarted := New(db)
	var wakes int
	check(db.QueryRow(`SELECT count(*) FROM hhc_web.outbox_event WHERE event_type='bulletin.online.wake' AND status='pending'`).Scan(&wakes))
	if wakes != 2 {
		t.Fatal("missing or duplicate durable wake", wakes)
	}
	event, found, err := restarted.Claim(ctx, now, time.Minute)
	if err != nil || !found || event.ID != wake || event.Attempts != 3 {
		t.Fatal("paused wake changed", event, err)
	}
	var unchanged bool
	check(db.QueryRow(`SELECT status='pending' AND attempts=1 AND next_attempt_at=$2 FROM hhc_web.outbox_event WHERE id=$1`, ensure, now.Add(time.Hour)).Scan(&unchanged))
	if !unchanged {
		t.Fatal("delayed request was changed")
	}
	var checkpoints int
	check(db.QueryRow(`SELECT count(*) FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=$1 AND phase='verified'`, job.ID).Scan(&checkpoints))
	if checkpoints != 1 {
		t.Fatal("paid proof lost", checkpoints)
	}
	var evidence bool
	check(db.QueryRow(`SELECT last_proof->>'revision'='current' FROM hhc_web.bulletin_cutover WHERE singleton`).Scan(&evidence))
	if !evidence {
		t.Fatal("activation proof missing")
	}
	resumed, err := restarted.ClaimOnlineBulletinExtraction(ctx, now.Add(time.Minute), onlinebulletins.RecognitionJobTimeout, 3)
	if err != nil || resumed == nil || resumed.ID != job.ID {
		t.Fatal("verified job not recovered", resumed, err)
	}
	key := onlinebulletins.RecognitionCheckpoint{Canonical: resumed.Canonical.Metadata, Page: page.Page, Phase: "verified", InputSHA256: fmt.Sprintf("%x", sha256.Sum256(mustJSON(page))), ProtocolSHA256: onlinebulletins.RecognitionProtocolSHA256(), Deployment: onlinebulletins.RecognitionDeployment, ModelVersion: onlinebulletins.RecognitionModelVersion}
	if saved, err := restarted.LoadRecognitionCheckpoint(ctx, *resumed, key, now.Add(time.Minute)); err != nil || saved == nil || saved.Phase != "verified" {
		t.Fatal("verified paid checkpoint not recoverable", err)
	}

}

func TestBulletinCutoverCompatibleRollbackAndProtocolFence(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, bridge, candidate := fixtureCutoverRelease("a"), fixtureCutoverRelease("b"), fixtureCutoverRelease("c")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(prepareFixture(ctx, db, bridge, old))
	check(finishFixture(ctx, db, fixtureCutoverProof(bridge), false))
	if rollbackFixture(ctx, db, old) == nil {
		t.Fatal("unprotected rollback accepted")
	}
	if prepareFixture(ctx, db, candidate, old) == nil {
		t.Fatal("unknown running pair accepted")
	}
	check(prepareFixture(ctx, db, candidate, bridge))
	if rollbackFixture(ctx, db, old) == nil {
		t.Fatal("unprotected rollback accepted after pause")
	}
	check(rollbackFixture(ctx, db, bridge))
	check(finishFixture(ctx, db, fixtureCutoverProof(bridge), true))
	candidate.Recognition = strings.Repeat("e", 64)
	check(prepareFixture(ctx, db, candidate, bridge))
	id := seedOnlineExtraction(t, db, time.Now().UTC())
	checkErr := finishFixture(ctx, db, fixtureCutoverProof(candidate), false)
	if checkErr == nil {
		t.Fatal("obsolete queued work permitted protocol switch")
	}
	// Resolve via the compatible bridge; no automatic re-spend on the new protocol.
	_, err := db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET status='failed' WHERE id=$1`, id)
	check(err)
	check(finishFixture(ctx, db, fixtureCutoverProof(candidate), false))
	if job, err := New(db).ClaimOnlineBulletinExtraction(ctx, time.Now().UTC(), time.Minute, 3); err != nil || job != nil {
		t.Fatal("old binary claimed new protocol", job, err)
	}
	check(prepareFixture(ctx, db, bridge, candidate))
	check(finishFixture(ctx, db, fixtureCutoverProof(bridge), false))
}

func TestBulletinCutoverLostWakeKeepsOriginalRetry(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	now := time.Now().UTC()
	repo := New(db)
	old, bridge := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = enqueueOnlineBulletinWake(ctx, tx, platform.NewID(), now); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	event, found, err := repo.Claim(ctx, now, time.Minute)
	if err != nil || !found {
		t.Fatal("missing old wake", err)
	}
	if err = prepareFixture(ctx, db, bridge, old); err != nil {
		t.Fatal(err)
	}
	// Even if the old sender terminated after enqueue and before its DB receipt,
	// the wake carries no authority. Restore one durable wake and leave its claim
	// and retry budget untouched.
	if err = finishFixture(ctx, db, fixtureCutoverProof(bridge), false); err != nil {
		t.Fatal(err)
	}
	var oldIntact bool
	var pending int
	if err = db.QueryRow(`SELECT status='processing' AND attempts=1 AND claimed_until=$2 FROM hhc_web.outbox_event WHERE id=$1`, event.ID, event.ClaimedUntil).Scan(&oldIntact); err != nil || !oldIntact {
		t.Fatal("lost prior delivery", err)
	}
	if err = db.QueryRow(`SELECT count(*) FROM hhc_web.outbox_event WHERE event_type='bulletin.online.wake' AND status='pending'`).Scan(&pending); err != nil || pending != 1 {
		t.Fatal("missing durable recovery wake", pending, err)
	}
}

func TestCutoverMissingInventoryAndLateActivate(t *testing.T) {
	for _, name := range []string{"omitted-old-revision", "empty-execution", "late-activate", "same-image-other-revision"} {
		t.Run(name, func(t *testing.T) {
			db := accessDB(t)
			cleanCutoverFixture(t, db)
			ctx := t.Context()
			old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
			if name == "late-activate" {
				if err := prepareFixture(ctx, db, old, fixtureCutoverRelease("d")); err != nil {
					t.Fatal(err)
				}
				if err := finishFixture(ctx, db, fixtureCutoverProof(old), false); err != nil {
					t.Fatal(err)
				}
			}
			if err := prepareFixture(ctx, db, next, old); err != nil {
				t.Fatal(err)
			}
			proof := fixtureCutoverProof(next)
			switch name {
			case "omitted-old-revision":
				proof.APIRevisions = proof.APIRevisions[:1]
			case "empty-execution":
				proof.Executions = []BulletinCutoverExecution{}
			case "same-image-other-revision":
				proof.Revision = "different"
				proof.APIRevisions[0].Name = "different"
			case "late-activate":
				if err := rollbackFixture(ctx, db, old); err != nil {
					t.Fatal(err)
				}
			}
			if err := finishFixture(ctx, db, proof, false); err == nil {
				t.Errorf("unsafe activation %s accepted", name)
			}
		})
	}
}

func TestCutoverReplayedProofRejectedAfterRoundTrip(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, bridge, candidate := fixtureCutoverRelease("a"), fixtureCutoverRelease("b"), fixtureCutoverRelease("c")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(prepareFixture(ctx, db, bridge, old))
	check(finishFixture(ctx, db, fixtureCutoverProof(bridge), false))
	check(prepareFixture(ctx, db, candidate, bridge))
	stale, err := bindFixtureProof(ctx, db, fixtureCutoverProof(candidate), false)
	check(err)
	check(finishFixture(ctx, db, stale, false))
	check(prepareFixture(ctx, db, bridge, candidate))
	check(finishFixture(ctx, db, fixtureCutoverProof(bridge), false))
	check(prepareFixture(ctx, db, candidate, bridge))
	if err := finishFixture(ctx, db, stale, false); err == nil {
		t.Error("C→B→C replayed previous inventory")
	}
}

func TestCutoverExpiredPaidWorkRecoversWithoutReplay(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, bridge, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b"), fixtureCutoverRelease("c")
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(prepareFixture(ctx, db, bridge, old))
	check(finishFixture(ctx, db, fixtureCutoverProof(bridge), false))
	repo, job, _, _ := progressFixture(t)
	page, result := progressPage(t, job, 1, 4, nil)
	persistProgressCheckpoint(t, repo, job, page, result)
	check(prepareFixture(ctx, db, next, bridge))
	var generation string
	check(db.QueryRow("SELECT generation FROM hhc_web.bulletin_cutover WHERE singleton").Scan(&generation))
	eventID := platform.NewID()
	_, err := db.Exec(`INSERT INTO hhc_web.outbox_event(id,destination,event_type,aggregate_type,aggregate_id,aggregate_version,payload_json,idempotency_key,status,next_attempt_at,attempts,claimed_until,created_at,updated_at)
 VALUES($1::uuid,'synthetic','bulletin.online.ensure_extraction','bulletin',$2,1,'{}',$1::text,'processing',now(),2,now()-interval '1 minute',now(),now())`, eventID, job.Canonical.IssueID)
	check(err)
	if err := finishFixture(ctx, db, fixtureCutoverProof(next), false); err == nil {
		t.Fatal("live claim cleared")
	}
	_, err = db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET lease_until=now()-interval '1 minute' WHERE id=$1`, job.ID)
	check(err)
	proof := fixtureCutoverProof(next)
	proof.Executions = proof.Executions[:2]
	check(finishFixture(ctx, db, proof, false))
	var status string
	var attempts, proofs int
	check(db.QueryRow(`SELECT status,attempts,(SELECT count(*) FROM hhc_web.online_bulletin_recognition_checkpoint WHERE job_id=$1 AND phase='verified') FROM hhc_web.online_bulletin_extraction_job WHERE id=$1`, job.ID).Scan(&status, &attempts, &proofs))
	if status != "failed" || attempts != job.Attempts || proofs != 1 {
		t.Fatal("ambiguous paid work was replayed or lost", status, attempts, proofs)
	}
	var auditCount int
	check(db.QueryRow(`SELECT count(*) FROM hhc_web.bulletin_cutover_recovery WHERE generation=$1 AND work_id IN ($2,$3)`, generation, job.ID, eventID).Scan(&auditCount))
	check(db.QueryRow(`SELECT status,attempts FROM hhc_web.outbox_event WHERE id=$1`, eventID).Scan(&status, &attempts))
	if auditCount != 2 || status != "pending" || attempts != 2 {
		t.Fatal("recovery evidence or same-event retry lost", auditCount, status, attempts)
	}
}

func TestCutoverOriginalCaptureSurvivesRerun(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	if err := prepareFixture(ctx, db, old, fixtureCutoverRelease("d")); err != nil {
		t.Fatal(err)
	}
	if err := finishFixture(ctx, db, fixtureCutoverProof(old), false); err != nil {
		t.Fatal(err)
	}
	run := platform.NewID()
	if err := prepareLegacyTransition(ctx, db, next, old, run+"-1", fixtureCapture(old)); err != nil {
		t.Fatal(err)
	}
	if err := RecordBulletinWatermarkStart(ctx, db, next, run+"-1", "current"); err != nil {
		t.Fatal(err)
	}
	different := fixtureCapture(next)
	different.Inventory.Revisions = append(different.Inventory.Revisions, "candidate")
	if err := prepareLegacyTransition(ctx, db, next, next, run+"-1", different); err != nil {
		t.Fatal(err)
	}
	saved, err := ReadBulletinCutoverPredecessor(ctx, db, run, next)
	if err != nil || saved.Release.API != old.API || !strings.Contains(string(saved.Capture.Snapshot), old.Extractor) || strings.Contains(string(saved.Capture.Snapshot), next.Extractor) || len(saved.Capture.Inventory.Revisions) != 2 || !saved.Capture.Recovery.WatermarkStarted || saved.Capture.Recovery.Settings["PREVIOUS_WATERMARK_JOB_IMAGE_REF"] != old.API {
		t.Fatalf("original predecessor overwritten: %v", err)
	}
	if err := rollbackFixture(ctx, db, old); err != nil {
		t.Fatal(err)
	}
	proof := fixtureCutoverProof(old)
	active, zero := false, 0
	proof.APIRevisions = append(proof.APIRevisions, BulletinCutoverRevision{Name: "candidate", Image: next.API, Active: &active, Replicas: &zero})
	proof, err = bindFixtureProof(ctx, db, proof, true)
	if err != nil {
		t.Fatal(err)
	}
	proof.RollbackVerified = false
	if err := finishFixture(ctx, db, proof, true); err == nil {
		t.Fatal("rollback reopened without restore/smoke")
	}
	proof.RollbackVerified = true
	if err := finishFixture(ctx, db, proof, true); err != nil {
		t.Fatal(err)
	}
}

func TestCutoverRejectsHistoricalGenerationAndWrongDirection(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, bridge, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b"), fixtureCutoverRelease("c")
	first, second := platform.NewID(), platform.NewID()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(prepareLegacyTransition(ctx, db, bridge, old, first, fixtureCapture(old)))
	check(RecordBulletinCandidateVerified(ctx, db, bridge, first, "current"))
	proof, err := bindFixtureProof(ctx, db, fixtureCutoverProof(bridge), false)
	check(err)
	check(finishFixture(ctx, db, proof, false))
	if err := finishFixture(ctx, db, proof, true); err == nil {
		t.Error("activation receipt accepted as rollback")
	}
	check(prepareLegacyTransition(ctx, db, next, bridge, second, fixtureCapture(bridge)))
	check(RecordBulletinCandidateVerified(ctx, db, next, second, "current"))
	check(finishFixture(ctx, db, fixtureCutoverProof(next), false))
	if err := prepareLegacyTransition(ctx, db, bridge, next, first, fixtureCapture(next)); err == nil {
		t.Error("historical generation reopened the gate")
	}
}

func TestCutoverRejectsInventoryOverflowWithoutPoisoningCapture(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	capture := fixtureCapture(old)
	for i := 1; i < 1000; i++ {
		capture.Inventory.Revisions = append(capture.Inventory.Revisions, fmt.Sprintf("revision-%d", i))
	}
	generation := platform.NewID()
	if err := prepareLegacyTransition(ctx, db, next, old, generation, capture); err != nil {
		t.Fatal(err)
	}
	extra := fixtureCapture(old)
	extra.Inventory.Revisions = append(extra.Inventory.Revisions, "overflow")
	if err := prepareLegacyTransition(ctx, db, next, old, generation, extra); err == nil {
		t.Error("oversized merged inventory accepted")
	}
	var count int
	if err := db.QueryRow("SELECT jsonb_array_length(capture->'inventory'->'revisions') FROM hhc_web.bulletin_cutover WHERE singleton").Scan(&count); err != nil || count != 1000 {
		t.Fatal("capture poisoned", count, err)
	}
}

func TestCutoverTerminalInventoryCannotRevokeLivePaidLease(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	_, job, _, _ := progressFixture(t)
	if err := prepareFixture(ctx, db, next, old); err != nil {
		t.Fatal(err)
	}
	proof := fixtureCutoverProof(next)
	proof.Executions = proof.Executions[:2]
	if err := finishFixture(ctx, db, proof, false); err == nil {
		t.Error("terminal cloud inventory revoked a live paid lease")
	}
	var status, lease string
	if err := db.QueryRow("SELECT status,COALESCE(lease_token::text,'') FROM hhc_web.online_bulletin_extraction_job WHERE id=$1", job.ID).Scan(&status, &lease); err != nil || status != "parsing" || lease != job.LeaseToken {
		t.Fatal("paid claim replaced", status, err)
	}
}

func TestCutoverSnapshotReturnsExactGenerationAndCanResumeRollback(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	if err := prepareFixture(ctx, db, old, fixtureCutoverRelease("d")); err != nil {
		t.Fatal(err)
	}
	if err := finishFixture(ctx, db, fixtureCutoverProof(old), false); err != nil {
		t.Fatal(err)
	}
	run := platform.NewID()
	generation := run + "-1"
	if err := prepareLegacyTransition(ctx, db, next, old, generation, fixtureCapture(old)); err != nil {
		t.Fatal(err)
	}
	if err := rollbackFixture(ctx, db, old); err != nil {
		t.Fatal(err)
	}
	saved, err := ReadBulletinCutoverPredecessor(ctx, db, run, next)
	if err != nil || saved.Generation != generation || !saved.RollbackStarted {
		t.Errorf("snapshot cannot restore actual generation: %q %v", saved.Generation, err)
	}
}

func TestCutoverOldRuntimeReleaseCannotClaimAfterOpen(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	next.RuntimeRelease = strings.Repeat("e", 40)
	if err := prepareFixture(ctx, db, next, old); err != nil {
		t.Fatal(err)
	}
	if err := finishFixture(ctx, db, fixtureCutoverProof(next), false); err != nil {
		t.Fatal(err)
	}
	repo := New(db)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	open, err := bulletinCutoverOpen(ctx, tx)
	if err != nil || open {
		t.Fatal("old same-protocol writer accepted", open, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	event, found, err := repo.Claim(ctx, time.Now().UTC().Add(time.Minute), time.Minute)
	if err != nil || found {
		t.Fatal("old outbox worker claimed bulletin work", event, found, err)
	}
	t.Setenv("RELEASE", next.RuntimeRelease)
	event, found, err = repo.Claim(ctx, time.Now().UTC().Add(time.Minute), time.Minute)
	if err != nil || !found || event.EventType != "bulletin.online.wake" {
		t.Fatal("new writer cannot wake", event, found, err)
	}
}

func TestCutoverUnprotectedScheduleRollbackRefusedEvenWithExactCapture(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	capture := fixtureCapture(old)
	capture.Snapshot = json.RawMessage(strings.Replace(string(capture.Snapshot), `"secrets":[]`, `"secrets":[],"triggerType":"Schedule","scheduleTriggerConfig":{"cronExpression":"*/1 * * * *","parallelism":1}`, 1))
	if err := prepareLegacyTransition(ctx, db, next, old, platform.NewID(), capture); err != nil {
		t.Fatal(err)
	}
	if err := rollbackFixture(ctx, db, old); err == nil {
		t.Fatal("unprotected scheduled fallback authorized")
	}
}

func TestCutoverUnprotectedFallbackCannotRestoreAdmission(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	_, job, _, _ := progressFixture(t)
	if err := prepareFixture(ctx, db, next, old); err != nil {
		t.Fatal(err)
	}
	proof := fixtureCutoverProof(next)
	proof.Executions = proof.Executions[:2]
	if err := finishFixture(ctx, db, proof, false); err == nil {
		t.Fatal("live claim permitted opening")
	}
	if err := rollbackFixture(ctx, db, old); err == nil {
		t.Error("unprotected predecessor authorized to restore its trigger while paused")
	}
	var paused, rollback bool
	var attempts int
	if err := db.QueryRow(`SELECT paused,rollback_started,(SELECT attempts FROM hhc_web.online_bulletin_extraction_job WHERE id=$1) FROM hhc_web.bulletin_cutover WHERE singleton`, job.ID).Scan(&paused, &rollback, &attempts); err != nil || !paused || rollback || attempts != job.Attempts {
		t.Fatal("unsafe fallback mutated control or paid claim", paused, rollback, attempts, err)
	}
}

func TestCutoverTerminalHistoryMayAgeOutButUnknownExecutionCannot(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	capture := fixtureCapture(old)
	capture.Inventory.TerminalExecutions = []string{"old-execution"}
	capture.Inventory.Executions = append(capture.Inventory.Executions, "never-proved")
	gen := platform.NewID()
	if err := prepareLegacyTransition(ctx, db, next, old, gen, capture); err != nil {
		t.Fatal(err)
	}
	if err := RecordBulletinCandidateVerified(ctx, db, next, gen, capture.CandidateRevision); err != nil {
		t.Fatal(err)
	}
	proof := fixtureCutoverProof(next)
	proof.Executions = proof.Executions[1:]
	if err := finishFixture(ctx, db, proof, false); err == nil {
		t.Fatal("unknown missing execution accepted")
	}
	// An independently observed terminal identity can age out of the listing.
	capture.Inventory.TerminalExecutions = append(capture.Inventory.TerminalExecutions, "never-proved")
	if err := prepareLegacyTransition(ctx, db, next, old, gen, capture); err != nil {
		t.Fatal(err)
	}
	if err := finishFixture(ctx, db, proof, false); err != nil {
		t.Fatal("known terminal history blocked recovery", err)
	}
}

func TestCutoverTerminalEvidenceSurvivesRejectedOpen(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	_, job, _, _ := progressFixture(t)
	if err := prepareFixture(ctx, db, next, old); err != nil {
		t.Fatal(err)
	}
	proof := fixtureCutoverProof(next)
	proof.Executions = proof.Executions[:2]
	if err := finishFixture(ctx, db, proof, false); err == nil {
		t.Fatal("live lease accepted")
	}
	if _, err := db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET lease_until=now()-interval '1 minute' WHERE id=$1`, job.ID); err != nil {
		t.Fatal(err)
	}
	// The old execution's terminal state was positively observed before the
	// live lease refused reopening; its history can now age out.
	proof.Executions = proof.Executions[1:]
	if err := finishFixture(ctx, db, proof, false); err != nil {
		t.Fatal("terminal observation was lost", err)
	}
}

func TestPendingBridgeCanBeReadBySameProtocolRepair(t *testing.T) {
	for _, readyCandidate := range []bool{false, true} {
		t.Run(fmt.Sprintf("ready-candidate-%t", readyCandidate), func(t *testing.T) {
			db := accessDB(t)
			cleanCutoverFixture(t, db)
			ctx := t.Context()
			old, b1, b2 := fixtureCutoverRelease("a"), fixtureCutoverRelease("b"), fixtureCutoverRelease("c")
			b2.RuntimeRelease = strings.Repeat("d", 40)
			run, repair := platform.NewID(), platform.NewID()
			first := fixtureCapture(old)
			if err := prepareLegacyTransition(ctx, db, b1, old, run+"-1", first); err != nil {
				t.Fatal(err)
			}
			if readyCandidate {
				if err := RecordBulletinCandidateVerified(ctx, db, b1, run+"-1", first.CandidateRevision); err != nil {
					t.Fatal(err)
				}
			}
			if err := RecordBulletinWatermarkStart(ctx, db, b1, run+"-1", first.CandidateRevision); err != nil {
				t.Fatal(err)
			}
			identity := &BulletinWatermarkJobIdentity{Image: old.API, RuntimeRelease: strings.Repeat("f", 40)}
			if err := PinBulletinWatermarkRecovery(ctx, db, b1, run+"-1", first.CandidateRevision, identity); err != nil {
				t.Fatal(err)
			}
			drift := &BulletinWatermarkJobIdentity{Image: b1.API, RuntimeRelease: b1.RuntimeRelease}
			if err := AuthorizeBulletinWatermarkRollback(ctx, db, b1, run+"-1", "401-1", first.CandidateRevision, drift); err == nil {
				t.Fatal("drift rebound authorization")
			}
			if err := AuthorizeBulletinWatermarkRollback(ctx, db, b1, run+"-1", "401-1", first.CandidateRevision, identity); err != nil {
				t.Fatal(err)
			}
			saved, err := ReadBulletinCutoverPredecessor(ctx, db, repair, b2)
			if err != nil || !saved.TakeoverAllowed || saved.Release != old || len(saved.Capture.Attempts) != 1 {
				t.Fatalf("same-protocol修正版無法讀取原快照: %+v %v", saved, err)
			}
			next := fixtureCapture(old)
			next.CandidateRevision = "repair"
			next.TakeoverFrom = run + "-1"
			next.Inventory.Revisions = append(next.Inventory.Revisions, first.CandidateRevision)
			next.Observed = &BulletinCutoverObserved{
				Ready:  BulletinCutoverObservedRevision{Revision: "old", Image: old.API, RuntimeRelease: old.RuntimeRelease},
				Latest: BulletinCutoverObservedRevision{Revision: first.CandidateRevision, Image: b1.API, RuntimeRelease: b1.RuntimeRelease},
			}
			if readyCandidate {
				next.Observed.Ready = next.Observed.Latest
			}
			bad := next
			bad.Observed = &BulletinCutoverObserved{Ready: next.Observed.Ready, Latest: BulletinCutoverObservedRevision{Revision: "unknown", Image: b1.API, RuntimeRelease: b1.RuntimeRelease}}
			if err := prepareLegacyTransition(ctx, db, b2, old, repair+"-1", bad); err == nil {
				t.Fatal("unknown latest revision accepted")
			}
			bad = next
			bad.TakeoverFrom = "stale"
			if err := prepareLegacyTransition(ctx, db, b2, old, repair+"-1", bad); err == nil {
				t.Fatal("stale generation accepted")
			}
			incompatible := b2
			incompatible.Update = strings.Repeat("a", 64)
			if err := prepareLegacyTransition(ctx, db, incompatible, old, repair+"-1", next); err == nil {
				t.Fatal("incompatible protocol accepted")
			}
			if err := prepareLegacyTransition(ctx, db, b2, old, repair+"-1", next); err != nil {
				t.Fatal(err)
			}
			saved, err = ReadBulletinCutoverPredecessor(ctx, db, repair, b2)
			if err != nil || saved.Generation != repair+"-1" || saved.Release != old || saved.Capture.Revision != first.Revision || len(saved.Capture.Attempts) != 2 || saved.Capture.Attempts[0].Verified != readyCandidate || saved.Capture.Attempts[1].Revision != next.CandidateRevision {
				t.Fatalf("repair lost original or attempt history: %+v %v", saved, err)
			}
			// This replacement follows the forward path. A recovery preflight for
			// this revision would explicitly invalidate that forward path.
			if err := RecordBulletinCandidateVerified(ctx, db, b1, run+"-1", first.CandidateRevision); err == nil {
				t.Fatal("superseded run verified itself")
			}
			if !saved.Capture.Recovery.WatermarkRollbackPending || saved.Capture.Recovery.WatermarkRecoveryIdentity == nil || *saved.Capture.Recovery.WatermarkRecoveryIdentity != *identity || !slices.Equal(saved.Capture.Recovery.WatermarkRollbackAttempts, []string{"401-1"}) {
				t.Fatal("watermark recovery authorization lost", saved.Capture.Recovery)
			}
			if err := AuthorizeBulletinWatermarkRollback(ctx, db, b1, run+"-1", "401-2", first.CandidateRevision, identity); err == nil {
				t.Fatal("superseded generation authorized watermark rollback")
			}
			proof := fixtureCutoverProof(b2)
			proof.Revision, proof.APIRevisions[0].Name = next.CandidateRevision, next.CandidateRevision
			if err := finishFixture(ctx, db, proof, false); err == nil {
				t.Fatal("unaccounted predecessor candidate accepted")
			}
			inactive, zero := false, 0
			proof.APIRevisions = append(proof.APIRevisions, BulletinCutoverRevision{Name: first.CandidateRevision, Image: b1.API, Active: &inactive, Replicas: &zero})
			if err := RecordBulletinCandidateVerified(ctx, db, b2, repair+"-1", next.CandidateRevision); err != nil {
				t.Fatal(err)
			}
			if err := finishFixture(ctx, db, proof, false); err == nil {
				t.Fatal("forward proof opened while watermark recovery was outstanding")
			}
			if err := ConfirmBulletinWatermarkForward(ctx, db, b1, run+"-1", first.CandidateRevision); err == nil {
				t.Fatal("superseded forward watermark proof accepted")
			}
			if err := RecordBulletinWatermarkStart(ctx, db, b2, repair+"-1", next.CandidateRevision); err != nil {
				t.Fatal(err)
			}
			if err := ConfirmBulletinWatermarkForward(ctx, db, b2, repair+"-1", next.CandidateRevision); err != nil {
				t.Fatal(err)
			}
			if err := finishFixture(ctx, db, proof, false); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRetiredRevisionEvidenceSurvivesAging(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, next := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	_, job, _, _ := progressFixture(t)
	if err := prepareFixture(ctx, db, next, old); err != nil {
		t.Fatal(err)
	}
	proof := fixtureCutoverProof(next)
	proof.Executions = proof.Executions[:2]
	if err := finishFixture(ctx, db, proof, false); err == nil {
		t.Fatal("live claim permitted activation")
	}
	if _, err := db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET lease_until=now()-interval '1 minute' WHERE id=$1`, job.ID); err != nil {
		t.Fatal(err)
	}
	proof.APIRevisions = proof.APIRevisions[:1]
	if err := finishFixture(ctx, db, proof, false); err != nil {
		t.Fatal("正向證明退役的 revision 老化後阻止開閘", err)
	}
}

func TestSameGenerationPrepareRetainsEarlierCandidate(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	old, target := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	run := platform.NewID()
	first := fixtureCapture(old)
	first.CandidateRevision = "api--bulletin-123-1"
	if err := prepareLegacyTransition(ctx, db, target, old, run+"-1", first); err != nil {
		t.Fatal(err)
	}
	if err := RecordBulletinCandidateVerified(ctx, db, target, run+"-1", first.CandidateRevision); err != nil {
		t.Fatal(err)
	}
	second := fixtureCapture(old)
	second.CandidateRevision = "api--bulletin-123-2"
	second.Observed = &BulletinCutoverObserved{
		Ready:  BulletinCutoverObservedRevision{Revision: first.CandidateRevision, Image: target.API, RuntimeRelease: target.RuntimeRelease},
		Latest: BulletinCutoverObservedRevision{Revision: first.CandidateRevision, Image: target.API, RuntimeRelease: target.RuntimeRelease},
	}
	second.Inventory.Revisions = append(second.Inventory.Revisions, first.CandidateRevision)
	if err := prepareLegacyTransition(ctx, db, target, old, run+"-1", second); err != nil {
		t.Fatal(err)
	}
	saved, err := ReadBulletinCutoverPredecessor(ctx, db, run, target)
	if err != nil || len(saved.Capture.Attempts) != 2 || !saved.Capture.Attempts[0].Verified || saved.Capture.Attempts[1].Verified {
		t.Fatalf("interrupted second attempt lost prior verification: %+v %v", saved, err)
	}
	// A restart can still prove the first candidate is serving while the
	// prepared but never deployed second candidate remains in the audit trail.
	third := second
	third.CandidateRevision = "api--bulletin-123-3"
	if err := prepareLegacyTransition(ctx, db, target, old, run+"-1", third); err != nil {
		t.Fatal(err)
	}
	saved, err = ReadBulletinCutoverPredecessor(ctx, db, run, target)
	if err != nil || len(saved.Capture.Attempts) != 3 || saved.Capture.Attempts[0].Revision != first.CandidateRevision || !saved.Capture.Attempts[0].Verified {
		t.Fatalf("restart lost attempt history: %+v %v", saved, err)
	}
}

func TestCutoverCompletedLegacyCaptureDoesNotBlockNextGeneration(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending=%t", pending), func(t *testing.T) {
			db := accessDB(t)
			cleanCutoverFixture(t, db)
			ctx := t.Context()
			old, next, following := fixtureCutoverRelease("a"), fixtureCutoverRelease("b"), fixtureCutoverRelease("c")
			if err := prepareFixture(ctx, db, next, old); err != nil {
				t.Fatal(err)
			}
			if !pending {
				if err := finishFixture(ctx, db, fixtureCutoverProof(next), false); err != nil {
					t.Fatal(err)
				}
			}
			// The previous implementation left its historical capture without the Job RELEASE field.
			if _, err := db.Exec(`UPDATE hhc_web.bulletin_cutover SET capture=capture #- '{recovery,settings,PREVIOUS_WATERMARK_JOB_RELEASE}' WHERE singleton`); err != nil {
				t.Fatal(err)
			}
			generation := platform.NewID()
			saved, err := ReadBulletinCutoverPredecessor(ctx, db, generation, following)
			if pending {
				if err == nil {
					t.Fatal("pending old capture accepted", saved)
				}
				if err = prepareLegacyTransition(ctx, db, following, next, generation, fixtureCapture(next)); err == nil {
					t.Fatal("pending missing identity overwritten")
				}
				return
			}
			if err != nil || saved.Generation != "" {
				t.Fatal("completed legacy capture blocked snapshot", saved, err)
			}
			if err = prepareLegacyTransition(ctx, db, following, next, generation, fixtureCapture(next)); err != nil {
				t.Fatal("completed old capture blocked next prepare", err)
			}
		})
	}
}

func TestCutoverRecoveryInvalidatesOnlyCurrentCandidate(t *testing.T) {
	for _, scenario := range []string{"first-recovery", "new-candidate-recovery", "legal-new-candidate"} {
		t.Run(scenario, func(t *testing.T) {
			db := accessDB(t)
			cleanCutoverFixture(t, db)
			ctx := t.Context()
			old, b, c := fixtureCutoverRelease("a"), fixtureCutoverRelease("b"), fixtureCutoverRelease("c")
			b.RuntimeRelease = strings.Repeat("b", 40)
			c.RuntimeRelease = strings.Repeat("c", 40)
			genB, genC := platform.NewID()+"-1", platform.NewID()+"-1"
			first := fixtureCapture(old)
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			check(prepareLegacyTransition(ctx, db, b, old, genB, first))
			check(RecordBulletinCandidateVerified(ctx, db, b, genB, first.CandidateRevision))
			check(RecordBulletinWatermarkStart(ctx, db, b, genB, first.CandidateRevision))
			check(RecordBulletinRecoveryStarted(ctx, db, b, genB, first.CandidateRevision))
			check(RecordBulletinRecoveryStarted(ctx, db, b, genB, first.CandidateRevision))
			if err := RecordBulletinCandidateVerified(ctx, db, b, genB, first.CandidateRevision); err == nil {
				t.Fatal("late verification allowed")
			}
			if err := RecordBulletinWatermarkStart(ctx, db, b, genB, first.CandidateRevision); err == nil {
				t.Fatal("late watermark start allowed")
			}
			if err := ConfirmBulletinWatermarkForward(ctx, db, b, genB, first.CandidateRevision); err == nil {
				t.Fatal("late first confirmation allowed")
			}
			if err := finishFixture(ctx, db, fixtureCutoverProof(b), false); err == nil {
				t.Fatal("late first activation allowed")
			}
			if scenario != "first-recovery" {
				firstIdentity := &BulletinWatermarkJobIdentity{Image: old.API, RuntimeRelease: strings.Repeat("f", 40)}
				check(PinBulletinWatermarkRecovery(ctx, db, b, genB, first.CandidateRevision, firstIdentity))
				next := fixtureCapture(old)
				next.CandidateRevision = "replacement"
				next.TakeoverFrom = genB
				next.Inventory.Revisions = append(next.Inventory.Revisions, first.CandidateRevision)
				next.Observed = &BulletinCutoverObserved{Ready: BulletinCutoverObservedRevision{Revision: "old", Image: old.API, RuntimeRelease: old.RuntimeRelease}, Latest: BulletinCutoverObservedRevision{Revision: first.CandidateRevision, Image: b.API, RuntimeRelease: b.RuntimeRelease}}
				check(prepareLegacyTransition(ctx, db, c, old, genC, next))
				check(RecordBulletinCandidateVerified(ctx, db, c, genC, next.CandidateRevision))
				check(RecordBulletinWatermarkStart(ctx, db, c, genC, next.CandidateRevision))
				p := fixtureCutoverProof(c)
				p.Revision, p.APIRevisions[0].Name = next.CandidateRevision, next.CandidateRevision
				inactive, zero := false, 0
				p.APIRevisions = append(p.APIRevisions, BulletinCutoverRevision{Name: first.CandidateRevision, Image: b.API, Active: &inactive, Replicas: &zero})
				if scenario == "new-candidate-recovery" {
					check(RecordBulletinRecoveryStarted(ctx, db, c, genC, next.CandidateRevision))
					drift := &BulletinWatermarkJobIdentity{Image: c.API, RuntimeRelease: c.RuntimeRelease}
					if err := AuthorizeBulletinWatermarkRollback(ctx, db, c, genC, "402-1", next.CandidateRevision, drift); err == nil {
						t.Fatal("foreign recovery identity authorized")
					}
					if err := ConfirmBulletinWatermarkForward(ctx, db, c, genC, next.CandidateRevision); err == nil {
						t.Fatal("late replacement confirmation allowed")
					}
					if err := finishFixture(ctx, db, p, false); err == nil {
						t.Fatal("late replacement activation allowed")
					}
				} else {
					check(ConfirmBulletinWatermarkForward(ctx, db, c, genC, next.CandidateRevision))
					check(finishFixture(ctx, db, p, false))
				}
			}
			var paused bool
			var wakes int
			check(db.QueryRow(`SELECT paused,(SELECT count(*) FROM hhc_web.outbox_event WHERE event_type='bulletin.online.wake') FROM hhc_web.bulletin_cutover`).Scan(&paused, &wakes))
			if scenario == "legal-new-candidate" {
				if paused || wakes != 1 {
					t.Fatal(paused, wakes)
				}
			} else if !paused || wakes != 0 {
				t.Fatal("rejected forward produced wake", paused, wakes)
			}
		})
	}
}

// Model transitions from the predecessor without the deployment fence so
// recovery tests can exercise already-live leases and stranded work.
func prepareLegacyTransition(ctx context.Context, db *sql.DB, target, observed BulletinCutoverRelease, generation string, capture BulletinCutoverCapture) error {
	return prepareBulletinCutover(ctx, db, target, observed, generation, capture, nil)
}

func TestInitialDeploymentExcludesLegacyWriters(t *testing.T) {
	db := accessDB(t)
	cleanCutoverFixture(t, db)
	ctx := t.Context()
	now := time.Now().UTC()
	id := seedOnlineExtraction(t, db, now)
	old, bridge := fixtureCutoverRelease("a"), fixtureCutoverRelease("b")
	generation := platform.NewID()
	prepare := func() error { return PrepareBulletinDeployment(ctx, db, bridge, old, generation, fixtureCapture(old)) }
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	if j, err := New(db).ClaimOnlineBulletinExtraction(ctx, now, time.Minute, 3); err != nil || j == nil {
		t.Fatal(err)
	}
	if err := prepare(); err == nil || !strings.Contains(err.Error(), "drained writers") {
		t.Fatal("live legacy claim", err)
	}
	_, err := db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET status='failed',lease_token=NULL,lease_until=NULL WHERE id=$1`, id)
	check(err)
	tx, err := db.BeginTx(ctx, nil)
	check(err)
	check(enqueueOnlineBulletinWake(ctx, tx, platform.NewID(), now))
	check(tx.Commit())
	check(prepare())
	check(prepare())
	write := func() error {
		_, err := db.Exec(`UPDATE hhc_web.online_bulletin_extraction_job SET updated_at=now() WHERE id=$1`, id)
		return err
	}
	if err := write(); err == nil || !strings.Contains(err.Error(), "initial writer fence") {
		t.Fatal("old writer admitted", err)
	}
	if _, err := db.Exec(`UPDATE hhc_web.outbox_event SET attempts=attempts+1 WHERE event_type='bulletin.online.wake'`); err == nil || !strings.Contains(err.Error(), "initial writer fence") {
		t.Fatal("old dispatcher admitted", err)
	}
	_, err = db.Exec(`INSERT INTO hhc_web.outbox_event(id,destination,event_type,aggregate_type,aggregate_id,aggregate_version,payload_json,idempotency_key,status,next_attempt_at,created_at,updated_at) VALUES($1::uuid,'synthetic','synthetic.other','bulletin',$1::uuid,1,'{}',$1::text,'pending',$2,$2,$2)`, platform.NewID(), now)
	check(err)
	check(RecordBulletinCandidateVerified(ctx, db, bridge, generation, "current"))
	check(finishFixture(ctx, db, fixtureCutoverProof(bridge), false))
	check(write())
}
