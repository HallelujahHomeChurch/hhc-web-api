package migrations

import (
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Replay the original receipt table and its expansion in an isolated namespace.
// Keep both legacy receipt types in place while applying the new constraint.
func TestBulletinExtractorDraftMigration(t *testing.T) {
	dsn := os.Getenv("HHW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("HHW_TEST_DATABASE_URL is not configured")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(query, args...); err != nil {
			t.Fatal(err)
		}
	}
	migrate := func(name string) {
		t.Helper()
		body, err := files.ReadFile("sql/" + name)
		if err != nil {
			t.Fatal(err)
		}
		exec(strings.ReplaceAll(string(body), "hhc_web.", "pg_temp."))
	}
	exec(`CREATE TEMP TABLE online_bulletin_revision(document_id uuid, revision bigint, PRIMARY KEY(document_id,revision));
 CREATE TEMP TABLE online_bulletin_layout_job(id uuid PRIMARY KEY);
 CREATE TEMP TABLE online_bulletin_extraction_job(id uuid PRIMARY KEY);
 INSERT INTO online_bulletin_revision SELECT md5(d::text)::uuid,r FROM generate_series(1,5) d CROSS JOIN generate_series(1,5) r;
 INSERT INTO online_bulletin_layout_job SELECT md5(('layout'||d)::text)::uuid FROM generate_series(1,5) d;
 INSERT INTO online_bulletin_extraction_job VALUES (md5('failed')::uuid)`)
	migrate("128_bulletin_history_import.sql")
	const legacy = `INSERT INTO pg_temp.bulletin_history_import
 (document_id,revision,document_version,issue_version,plan_checksum,source_asset_id,failed_job_id,layout_job_id,provenance)
 VALUES (md5($1)::uuid,1,2,5,repeat('a',64),repeat('b',32),$2,md5('layout'||$1)::uuid,'[{}]')`
	exec(legacy, "1", nil)
	exec(strings.Replace(legacy, "$2", "md5('failed')::uuid", 1), "2")
	migrate("130_bulletin_extractor_draft.sql")
	exec(legacy, "3", nil)
	var count int
	if err := tx.QueryRow(`SELECT count(*) FROM pg_temp.bulletin_history_import WHERE revision=1 AND document_version=2 AND extractor_draft IS NULL`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("legacy receipts: count=%d err=%v", count, err)
	}
	const insert = `INSERT INTO pg_temp.bulletin_history_import
 (document_id,revision,document_version,issue_version,plan_checksum,source_asset_id,failed_job_id,layout_job_id,provenance,extractor_draft)
 VALUES (md5('4')::uuid,4,6,5,repeat('c',64),repeat('d',32),NULL,md5('layout4')::uuid,'[{}]',
 jsonb_build_object('documentId',md5('4')::uuid,'version',5,'baseRevision',1,'localRevision',3,
 'extractionJobId',md5('extracted')::uuid,'layoutJobId',md5('prior')::uuid))`
	reject := func(query, code string) {
		t.Helper()
		exec("SAVEPOINT invalid")
		_, err := tx.Exec(query)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
		exec("ROLLBACK TO SAVEPOINT invalid")
	}
	for _, pair := range [][2]string{
		{"'version',5", "'version',6"},
		{"'localRevision',3", "'localRevision',2"},
		{"'baseRevision',1", "'baseRevision',2"},
		{"'localRevision',3", "'localRevision','3'"},
		{"'version',5", "'version',5.0"},
		{"'documentId',md5('4')", "'documentId',md5('5')"},
		{"'layoutJobId',md5('prior')::uuid", "'layoutJobId',NULL"},
		{"md5('prior')", "md5('extracted')"},
		{"md5('prior')", "md5('layout4')"},
		{"'extractionJobId'", "'other'"},
		{"NULL", "md5('failed')::uuid"},
		{"'baseRevision',1", "'baseRevision',1,'extra',1"},
	} {
		reject(strings.Replace(insert, pair[0], pair[1], 1), "23514")
	}
	for _, draft := range []string{"NULL", "'null'", "'{}'", "'[]'"} {
		reject(insert[:strings.Index(insert, "jsonb_build_object")]+draft+")", "23514")
	}
	exec(insert)
	reject(insert, "23505")
	reject(`UPDATE pg_temp.bulletin_history_import SET revision=2 WHERE document_id=md5('1')::uuid`, "23514")
	reject(`UPDATE pg_temp.bulletin_history_import SET document_version=3 WHERE document_id=md5('2')::uuid`, "23514")
	reject(`UPDATE pg_temp.bulletin_history_import SET layout_job_id=md5('unknown')::uuid WHERE document_id=md5('4')::uuid`, "23503")
}
