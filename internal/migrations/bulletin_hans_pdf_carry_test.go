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

// Upgrade a real v125 approval pair in an isolated namespace. No live receipt
// is rewritten during migration, upload, publication failure or withdrawal.
func TestBulletinHansPDFCarryMigration(t *testing.T) {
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
	exec := func(q string) {
		t.Helper()
		if _, err := tx.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	migrate := func(file string) {
		t.Helper()
		body, err := files.ReadFile("sql/" + file)
		if err != nil {
			t.Fatal(err)
		}
		exec(strings.ReplaceAll(string(body), "hhc_web.", "pg_temp."))
	}
	count := func(want int) {
		t.Helper()
		var got int
		if err := tx.QueryRow("SELECT count(*) FROM pg_temp.bulletin_history_current").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("got %d current editions, want %d", got, want)
		}
	}
	reject := func(q, code string) {
		t.Helper()
		exec("SAVEPOINT invalid")
		_, err := tx.Exec(q)
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != code {
			t.Fatalf("wanted SQLSTATE %s, got %v", code, err)
		}
		exec("ROLLBACK TO invalid")
	}
	exec(`CREATE TEMP TABLE bulletin_issue(id uuid PRIMARY KEY,issue_number int,issue_date date,status text,version bigint);
 CREATE TEMP TABLE bulletin_version(issue_id uuid,series text,locale text,pdf_asset_id text,verified_pdf_asset_id text,pdf_sha256 text,status text,version bigint,title text,subtitle text);
 CREATE TEMP TABLE bulletin_published_version(issue_id uuid,series text,locale text,asset_id text);
 CREATE TEMP TABLE online_bulletin_document(id uuid,issue_id uuid,series text,content_locale text,published_revision bigint,metadata_sync_pending boolean);
 CREATE TEMP TABLE online_bulletin_publication(document_id uuid,revision bigint,canonical_metadata jsonb,PRIMARY KEY(document_id,revision));
 CREATE TEMP TABLE online_bulletin_revision(document_id uuid,revision bigint,source_asset_checksum text);
 CREATE TEMP TABLE publication_workflow(id uuid PRIMARY KEY,resource_id uuid,resource_type text,workflow_type text,series text,locale text,aggregate_version bigint,asset_id text);
 CREATE FUNCTION pg_temp.reject_online_bulletin_history_update() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN RAISE EXCEPTION 'immutable' USING ERRCODE='23514'; END $$;
 INSERT INTO bulletin_issue VALUES(md5('i')::uuid,1200,'2020-01-01','published',7);
 INSERT INTO bulletin_version SELECT id,'general','zh-Hant','original','original',repeat('a',64),'published',2,'title','' FROM bulletin_issue;
 INSERT INTO bulletin_version SELECT id,'general','zh-Hans','',NULL,'','draft',2,'title','' FROM bulletin_issue;
 INSERT INTO bulletin_published_version SELECT id,'general','zh-Hant','original' FROM bulletin_issue;
 INSERT INTO online_bulletin_document SELECT md5(locale)::uuid,issue_id,series,locale,3,false FROM bulletin_version;
 INSERT INTO online_bulletin_revision SELECT id,3,repeat('a',64) FROM online_bulletin_document;
 INSERT INTO online_bulletin_publication SELECT id,3,'{"title":"title","subtitle":"","issueNumber":1200,"date":"2020-01-01"}' FROM online_bulletin_document;
 INSERT INTO publication_workflow SELECT md5('w')::uuid,id,'bulletin','bulletin_publish','general','zh-Hans',9,'added' FROM bulletin_issue`)
	migrate("125_bulletin_history_approval.sql")
	exec(`INSERT INTO bulletin_history_approval(document_id,revision,issue_number,issue_version,source_checksum,plan_checksum,approved_by)
 SELECT id,3,1200,7,repeat('a',64),repeat('b',64),'original' FROM online_bulletin_document`)
	count(2)
	migrate("131_bulletin_hans_pdf_carry.sql")
	count(2)
	const attach = `INSERT INTO bulletin_hans_pdf_carry VALUES(md5('i')::uuid,'attach',7,8,NULL,md5('zh-Hant')::uuid,3,md5('zh-Hans')::uuid,3,
 repeat('b',64),'original','added',repeat('c',64),3,NULL,md5('user')::uuid,'req',now())`
	const publish = `INSERT INTO bulletin_hans_pdf_carry VALUES(md5('i')::uuid,'publish',7,9,8,md5('zh-Hant')::uuid,3,md5('zh-Hans')::uuid,3,
 repeat('b',64),'original','added',repeat('c',64),4,md5('w')::uuid,md5('user')::uuid,'req2',now())`
	reject(publish, "23503")
	reject(strings.Replace(attach, "7,8", "7,9", 1), "23514")
	reject(strings.Replace(attach, "'b'", "'f'", 1), "23503")
	reject(strings.Replace(attach, "'added'", "'original'", 1), "23514")
	exec(`UPDATE bulletin_issue SET version=8,status='draft';
 UPDATE bulletin_version SET version=3,pdf_asset_id='added',verified_pdf_asset_id='added',pdf_sha256=repeat('c',64) WHERE locale='zh-Hans'`)
	count(0)
	exec(attach)
	count(2)
	reject("UPDATE bulletin_hans_pdf_carry SET request_id='different'", "23514")
	reject(strings.Replace(publish, "7,9,8", "7,9,NULL", 1), "23514")
	exec(`UPDATE bulletin_issue SET version=9,status='publishing'; UPDATE bulletin_version SET version=4,status='publishing' WHERE locale='zh-Hans'`)
	count(0)
	exec(publish)
	count(2)
	for _, change := range []string{
		"UPDATE bulletin_issue SET version=10",
		"UPDATE bulletin_issue SET issue_date='2020-01-02'",
		"UPDATE bulletin_version SET title='changed' WHERE locale='zh-Hans'",
		"UPDATE bulletin_version SET pdf_sha256=repeat('d',64) WHERE locale='zh-Hant'",
		"UPDATE bulletin_version SET pdf_sha256=repeat('d',64) WHERE locale='zh-Hans'",
		"UPDATE publication_workflow SET asset_id='other'",
		"UPDATE online_bulletin_document SET metadata_sync_pending=true WHERE content_locale='zh-Hant'",
		"UPDATE bulletin_history_approval SET revoked_at=now() WHERE document_id=md5('zh-Hans')::uuid",
	} {
		t.Log(change)
		exec("SAVEPOINT tamper")
		exec(change)
		count(0)
		exec("ROLLBACK TO tamper")
	}
	exec(`UPDATE bulletin_version SET status='draft' WHERE locale='zh-Hans'; UPDATE bulletin_issue SET status='published'`)
	count(2)
	exec(`UPDATE bulletin_version SET status='published' WHERE locale='zh-Hans'`)
	count(2)
	result, err := tx.Exec("UPDATE bulletin_history_approval SET revoked_at=now() WHERE revoked_at IS NULL AND issue_version=7")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	count(0)
}
