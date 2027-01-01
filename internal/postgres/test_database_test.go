package postgres

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/migrations"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

func accessDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("HHW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("HHW_TEST_DATABASE_URL is not configured")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err = migrations.Run(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	// Application fixtures start after the compatible bridge has been installed.
	// Leave paused or active transitions untouched, including nested fixture setup.
	if _, err = db.Exec(`UPDATE hhc_web.bulletin_cutover SET recognition_protocol=$1,update_protocol=$2
 WHERE singleton AND NOT paused AND active_release IS NULL AND generation IS NULL AND (recognition_protocol,update_protocol) IS DISTINCT FROM ($1,$2)`, onlinebulletins.RecognitionProtocolSHA256(), onlinebulletins.UpdateProtocolSHA256()); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`DELETE FROM hhc_web.outbox_event; DELETE FROM hhc_web.public_projection WHERE resource_type IN ('bulletin_issue','bulletin_latest')`); err != nil {
		t.Fatal(err)
	}
	return db
}
