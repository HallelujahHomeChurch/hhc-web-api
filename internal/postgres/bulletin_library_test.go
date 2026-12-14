package postgres

import (
	"testing"
	"time"
)

func TestLibraryCurrentSentenceScope(t *testing.T) {
	db := accessDB(t)
	_, job, _ := seedReaderPublication(t, db, time.Now().UTC())
	id := job.Canonical.IssueID
	check := func(want int) {
		t.Helper()
		var count, distinct, body int
		err := db.QueryRow(`SELECT count(*),count(distinct sentence_id),count(*) filter(where block_id='body-text' and section_kind='sermon' and component_id='body' and length(sentence_text)>0 and source_checksum=$2) FROM hhc_web.bulletin_current_sentence WHERE issue_id=$1`, id, job.SourceAssetChecksum).Scan(&count, &distinct, &body)
		if err != nil {
			t.Fatal(err)
		}
		var articles int
		if err := db.QueryRow(`SELECT count(*) FROM hhc_web.bulletin_current_article a
     JOIN hhc_web.bulletin_current_paragraph p USING(document_id,revision,component_id)
     WHERE a.issue_id=$1 AND a.content_locale='zh-Hant' AND a.section_kind='sermon' AND length(a.title)>0
     AND p.block_id='body-text' AND length(p.paragraph_text)>0 AND cardinality(p.sentence_ids)=1`, id).Scan(&articles); err != nil || articles != want {
			t.Fatalf("article and paragraph scope: got %d want %d: %v", articles, want, err)
		}
		if count != want || distinct != count || body != want {
			t.Fatalf("unexpected sentence set %d %d %d", count, distinct, body)
		}
	}
	check(1)
	check(1)
	if _, err := db.Exec("UPDATE hhc_web.bulletin_issue SET issue_number=1738 WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	check(0)
	if _, err := db.Exec("UPDATE hhc_web.bulletin_issue SET issue_number=1809 WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	check(1)
	if _, err := db.Exec("UPDATE hhc_web.online_bulletin_document SET published_revision=NULL WHERE issue_id=$1", id); err != nil {
		t.Fatal(err)
	}
	check(0)
}
