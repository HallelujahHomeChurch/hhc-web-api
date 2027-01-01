package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/migrations"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/postgres"
)

func runBulletinCutover(ctx context.Context, db *sql.DB, action, raw string) (err error) {
	defer func() {
		if err == nil {
			fmt.Printf("BULLETIN_CUTOVER_CONTROL %s %x\n", action, sha256.Sum256([]byte(raw)))
		}
	}()
	db.SetMaxOpenConns(1)
	defer db.Close()
	var input struct {
		API                    string                                 `json:"api"`
		Extractor              string                                 `json:"extractor"`
		PreviousAPI            string                                 `json:"previousAPI"`
		PreviousExtractor      string                                 `json:"previousExtractor"`
		Proof                  postgres.BulletinCutoverProof          `json:"proof"`
		Generation             string                                 `json:"generation"`
		Capture                postgres.BulletinCutoverCapture        `json:"capture"`
		Inventory              postgres.BulletinCutoverInventory      `json:"inventory"`
		PreviousRuntimeRelease string                                 `json:"previousRuntimeRelease"`
		RuntimeRelease         string                                 `json:"runtimeRelease"`
		Revision               string                                 `json:"revision"`
		WatermarkJobIdentity   *postgres.BulletinWatermarkJobIdentity `json:"watermarkJobIdentity"`
	}
	if len(raw) == 0 || len(raw) > 1<<20 || json.Unmarshal([]byte(raw), &input) != nil {
		return errors.New("invalid bulletin cutover input")
	}
	previous := postgres.NewBulletinCutoverRelease(input.PreviousAPI, input.PreviousExtractor, input.PreviousRuntimeRelease)
	target := postgres.NewBulletinCutoverRelease(input.API, input.Extractor, input.RuntimeRelease)
	switch action {
	case "prepare":
		// Close before later migrations touch protocol-owned state. On the first
		// introduction old binaries still share the predecessor protocol.
		var exists, evidence, ledger bool
		if err := db.QueryRowContext(ctx, `SELECT to_regclass('hhc_web.bulletin_cutover') IS NOT NULL,
 EXISTS(SELECT FROM information_schema.columns WHERE table_schema='hhc_web' AND table_name='bulletin_cutover' AND column_name='generation'),
 EXISTS(SELECT FROM information_schema.columns WHERE table_schema='hhc_web' AND table_name='bulletin_cutover_generation' AND column_name='attempts')`).Scan(&exists, &evidence, &ledger); err != nil {
			return err
		}
		if exists && !evidence {
			var idle bool
			if err := db.QueryRowContext(ctx, `SELECT NOT paused AND active_release IS NULL AND pending_release IS NULL FROM hhc_web.bulletin_cutover WHERE singleton`).Scan(&idle); err != nil || !idle {
				return errors.New("legacy bulletin control has unresolved transition")
			}
		}
		if !ledger {
			if err := migrations.RunBulletinControlSchema(ctx, db); err != nil {
				return err
			}
		}
		if err := postgres.PrepareBulletinDeployment(ctx, db, target, previous, input.Generation, input.Capture); err != nil {
			return err
		}
		return migrations.Run(ctx, db)
	case "verify-candidate":
		return postgres.RecordBulletinCandidateVerified(ctx, db, target, input.Generation, input.Revision)
	case "record-bulletin-recovery":
		return postgres.RecordBulletinRecoveryStarted(ctx, db, target, input.Generation, input.Revision)
	case "pin-watermark-recovery":
		return postgres.PinBulletinWatermarkRecovery(ctx, db, target, input.Generation, input.Revision, input.WatermarkJobIdentity)
	case "authorize-watermark-rollback":
		return postgres.AuthorizeBulletinWatermarkRollback(ctx, db, target, input.Generation, input.Revision, input.Capture.CandidateRevision, input.WatermarkJobIdentity)
	case "confirm-watermark-forward":
		return postgres.ConfirmBulletinWatermarkForward(ctx, db, target, input.Generation, input.Revision)
	case "mark-watermark":
		return postgres.RecordBulletinWatermarkStart(ctx, db, target, input.Generation, input.Revision)
	case "check-rollback":
		return postgres.CheckBulletinCutoverRollback(ctx, db, target, previous, input.Generation, input.Inventory, input.Revision)
	case "snapshot":
		saved, err := postgres.ReadBulletinCutoverPredecessor(ctx, db, input.Generation, target)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(saved)
		if err != nil {
			return err
		}
		encoded := base64.StdEncoding.EncodeToString(raw)
		const chunkSize = 3000
		count := (len(encoded) + chunkSize - 1) / chunkSize
		for i := 0; i < count; i++ {
			end := min((i+1)*chunkSize, len(encoded))
			// Only the validated non-secret template is exported into private
			// migration-job logs, never a public artifact or runner stdout.
			fmt.Printf("BULLETIN_CUTOVER_SNAPSHOT %d/%d %s\n", i+1, count, encoded[i*chunkSize:end])
		}
		return nil
	case "activate", "rollback":
		if input.Generation != input.Proof.Generation {
			return errors.New("bulletin proof generation differs from command")
		}
		input.Proof.CommandTarget = target
		input.Proof.CommandPrevious = previous
		return postgres.FinishBulletinCutover(ctx, db, input.Proof, action == "rollback")
	default:
		return errors.New("unknown bulletin cutover operation")
	}
}
