package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/auditclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/migrations"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/platform"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/postgres"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/recordings"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Exercise the regular CMS router with private Gateway credentials and a
// database-backed broadcast. The proxy consumes the committed response then
// closes the client socket before delivering any headers.
func TestRecordingChatCommittedRetry(t *testing.T) {
	dsn := os.Getenv("HHW_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires a disposable PostgreSQL database")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Run(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	user := platform.NewID()
	ctx := auditclient.WithProvenance(context.Background(), user, "chat-test")
	repo := postgres.NewRecordingRepository(db).WithAudit(postgres.NewAuditOutbox(db))
	now := time.Now().UTC()
	b, err := repo.CreateBroadcast(ctx, recordings.BroadcastCreateInput{Title: "Test", OperationKey: platform.NewID()}, user, now)
	if err != nil {
		t.Fatal(err)
	}
	id := b.View.RecordingID
	defer db.Exec("DELETE FROM hhc_web.member_recording WHERE id=$1", id)
	setState := func() {
		t.Helper()
		raw, e := json.Marshal(b)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec("UPDATE hhc_web.member_recording_broadcast SET payload_json=$2 WHERE recording_id=$1", id, raw); e != nil {
			t.Fatal(e)
		}
	}
	b.View.Announced = true
	b.View.Phase = "live"
	setState()
	handler := func(decision string) http.Handler {
		return NewWithContent(nil, nil, nil, nil, "api-gateway", "", false).WithoutDapr(true).WithGatewayPrivateTokens("fixture", "").WithBulletinEntitlements(entitlementCheckerStub{decision: decision}).WithRecordings(recordings.NewService(repo, "", nil, func() time.Time { return now })).Routes()
	}
	body := func(key, text string) string { return fmt.Sprintf(`{"clientMessageId":"%s","text":"%s"}`, key, text) }
	key := platform.NewID()
	original := body(key, "平安")
	server := httptest.NewTLSServer(handler("allow"))
	defer server.Close()
	post := func(raw string) (*http.Response, error) {
		req, e := http.NewRequest("POST", server.URL+"/api/member/recordings/"+id+"/chat/messages", strings.NewReader(raw))
		if e != nil {
			return nil, e
		}
		req.Header.Set(privateServiceCallerHeader, "api-gateway")
		req.Header.Set(privateServiceTokenHeader, "fixture")
		req.Header.Set("X-HHC-User-ID", user)
		req.Header.Set("X-HHC-Auth-Provider", "account-api")
		return server.Client().Do(req)
	}
	check := func(raw string, status int) recordings.ChatReceipt {
		t.Helper()
		res, e := post(raw)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		data, e := io.ReadAll(res.Body)
		if e != nil || res.StatusCode != status {
			t.Fatalf("want %d, got %d: %s (%v)", status, res.StatusCode, data, e)
		}
		if status == 429 && res.Header.Get("Retry-After") != "2" {
			t.Fatal("missing retry interval")
		}
		var v struct{ Data recordings.ChatReceipt }
		if e = json.Unmarshal(data, &v); e != nil {
			t.Fatal(e)
		}
		return v.Data
	}
	check(original, 404)
	if _, err = db.Exec("INSERT INTO hhc_web.recording_chat_room(recording_id) VALUES($1)", id); err != nil {
		t.Fatal(err)
	}
	check(body(platform.NewID(), "   "), 400)
	check(body(platform.NewID(), strings.Repeat("字", 201)), 400)
	check(body("invalid-id", "平安"), 400)
	check(fmt.Sprintf(`{"clientMessageId":"%s","text":"平安","author":"someone"}`, key), 400)
	ack := make(chan recordings.ChatReceipt, 1)
	drop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		incoming, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
			return
		}
		res, e := post(string(incoming))
		if e != nil || res.StatusCode != 201 {
			t.Errorf("first submit: %v %v", res, e)
			return
		}
		defer res.Body.Close()
		var v struct{ Data recordings.ChatReceipt }
		if e = json.NewDecoder(res.Body).Decode(&v); e != nil {
			t.Error(e)
			return
		}
		ack <- v.Data
		h, _, e := w.(http.Hijacker).Hijack()
		if e != nil {
			t.Error(e)
			return
		}
		h.Close()
	}))
	defer drop.Close()
	if res, e := drop.Client().Post(drop.URL, "application/json", strings.NewReader(original)); e == nil {
		res.Body.Close()
		t.Fatal("client received a response")
	}
	first := <-ack
	if first.ID == "" || first.ClientMessageID != key || first != check(original, 200) {
		t.Fatal("different retry receipt")
	}
	check(body(key, "other"), 409)
	check(body(platform.NewID(), "new"), 429)
	if _, err = db.Exec("INSERT INTO hhc_web.recording_chat_mute VALUES($1,$2)", id, user); err != nil {
		t.Fatal(err)
	}
	check(body(platform.NewID(), "new"), 403)
	check(original, 200)
	if _, err = db.Exec("DELETE FROM hhc_web.recording_chat_mute WHERE recording_id=$1", id); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("UPDATE hhc_web.recording_chat_room SET paused=true WHERE recording_id=$1", id); err != nil {
		t.Fatal(err)
	}
	check(body(platform.NewID(), "paused"), 409)
	check(original, 200)
	if _, err = db.Exec("UPDATE hhc_web.recording_chat_room SET paused=false WHERE recording_id=$1", id); err != nil {
		t.Fatal(err)
	}
	b.View.Phase = "processing"
	setState()
	check(body(platform.NewID(), "new"), 409)
	check(original, 200)
	b.Revoked = true
	setState()
	check(original, 404)
	b.Revoked = false
	b.View.Phase = "live"
	setState()
	// Independent HTTP requests for the same key race after the slow-mode window.
	now = now.Add(3 * time.Second)
	next := body(platform.NewID(), "concurrent")
	var wg sync.WaitGroup
	statuses := make(chan int, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, e := post(next)
			if e != nil {
				t.Error(e)
				return
			}
			defer r.Body.Close()
			statuses <- r.StatusCode
		}()
	}
	wg.Wait()
	close(statuses)
	counts := map[int]int{}
	for s := range statuses {
		counts[s]++
	}
	if counts[201] != 1 || counts[200] != 7 {
		t.Fatal(counts)
	}
	var n int
	if err = db.QueryRow("SELECT count(*) FROM hhc_web.recording_chat_message WHERE recording_id=$1", id).Scan(&n); err != nil || n != 2 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
	denied := httptest.NewTLSServer(handler("deny"))
	defer denied.Close()
	server = denied
	check(original, 404)
}
