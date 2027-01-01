package postgres

import (
	"context"
	"database/sql"
	"errors"
)

// The old API and extractor cannot observe our gate. Install this temporary
// database fence in the same transaction as the first deployment pause.
// Readers, notes, receipts, notifications and unrelated outbox rows stay live.
var initialWriterTables = []string{
	"online_bulletin_extraction_job", "online_bulletin_update_job", "online_bulletin_layout_job", "online_bulletin_conversion_job",
	"online_bulletin_document", "online_bulletin_revision", "online_bulletin_publication", "online_bulletin_publication_intent",
	"online_bulletin_confirmation", "online_bulletin_mapping", "online_bulletin_simplified_operation", "online_bulletin_simplified_authorization",
	"bulletin_independent_release", "bulletin_issue", "bulletin_version", "bulletin_published_version", "outbox_event",
}

func initialWriterFence(ctx context.Context, tx *sql.Tx, install bool) error {
	if _, err := tx.ExecContext(ctx, "SET LOCAL lock_timeout='3s'"); err != nil {
		return err
	}
	if install {
		if _, err := tx.ExecContext(ctx, `CREATE OR REPLACE FUNCTION hhc_web.bulletin_initial_writer_fence() RETURNS trigger LANGUAGE plpgsql AS $$
  BEGIN
    IF TG_TABLE_NAME='outbox_event' THEN
      IF TG_OP='DELETE' THEN
        IF OLD.event_type NOT LIKE 'bulletin.online.%' AND OLD.event_type<>'bulletin.publish.ensure_asset' THEN RETURN OLD; END IF;
      ELSIF NEW.event_type NOT LIKE 'bulletin.online.%' AND NEW.event_type<>'bulletin.publish.ensure_asset' THEN RETURN NEW;
      END IF;
    END IF;
    RAISE EXCEPTION 'bulletin initial writer fence' USING ERRCODE='55000';
  END $$`); err != nil {
			return err
		}
	}
	for _, table := range initialWriterTables {
		// Static allowlist only. DDL locks serialize the drain check with legacy claims.
		statement := "DROP TRIGGER IF EXISTS bulletin_initial_writer ON hhc_web." + table
		if install {
			statement = "CREATE OR REPLACE TRIGGER bulletin_initial_writer BEFORE INSERT OR UPDATE OR DELETE ON hhc_web." + table + " FOR EACH ROW EXECUTE FUNCTION hhc_web.bulletin_initial_writer_fence()"
		}
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	if !install {
		return nil
	}
	var busy bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM hhc_web.online_bulletin_extraction_job WHERE NOT superseded AND status='parsing')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_update_job WHERE status='planning')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_layout_job WHERE status='validating')
 OR EXISTS(SELECT FROM hhc_web.online_bulletin_conversion_job WHERE status='converting')
 OR EXISTS(SELECT FROM hhc_web.outbox_event WHERE status='processing' AND (event_type LIKE 'bulletin.online.%' OR event_type='bulletin.publish.ensure_asset'))`).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return errors.New("initial bulletin deployment requires drained writers")
	}
	return nil
}
