package httpapi

import (
	"bufio"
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
		return NewWithContent(nil, nil, nil, nil, "api-gateway", "", false).WithoutDapr(true).WithGatewayPrivateTokens("fixture", "fixture-live").WithBulletinEntitlements(entitlementCheckerStub{decision: decision}).WithRecordings(recordings.NewService(repo, "", nil, func() time.Time { return now })).Routes()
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
	// A newly created broadcast snapshots the on-by-default policy.
	if enabled, e := repo.ChatEnabled(ctx, id); e != nil || !enabled {
		t.Fatalf("chat enabled=%v err=%v", enabled, e)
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
	// Exercise the staff routes through the same private router as the live console.
	operator := platform.NewID()
	adminURL := "/api/admin/broadcasts/" + id + "/chat"
	read, write := "cms:recordings:read", "cms:recordings:write cms:recordings:publish"
	admin := func(method, path, scopes, raw string, status int) string {
		t.Helper()
		req, e := http.NewRequest(method, server.URL+path, strings.NewReader(raw))
		if e != nil {
			t.Fatal(e)
		}
		trustedBulletinAudit(req, scopes)
		req.Header.Set("X-HHC-User-ID", operator)
		req.Header.Del("Dapr-Caller-App-Id")
		req.Header.Set(privateServiceCallerHeader, "api-gateway")
		req.Header.Set(privateServiceTokenHeader, "fixture-live")
		res, e := server.Client().Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		result, e := io.ReadAll(res.Body)
		if e != nil || res.StatusCode != status {
			t.Fatalf("%s %s: %s %s %v", method, path, res.Status, result, e)
		}
		return string(result)
	}
	for _, path := range []string{adminURL, "/api/admin/broadcast-defaults/chat"} {
		if !strings.Contains(admin("GET", path, read, "", 200), `"enabled":true`) {
			t.Fatal("missing enabled")
		}
		admin("GET", path, write, "", 403)
		admin("PUT", path, "cms:recordings:write", `{"enabled":false}`, 403)
		admin("PUT", path, "cms:recordings:publish", `{"enabled":false}`, 403)
		admin("PUT", path, write, `{}`, 400)
	}
	admin("PUT", "/api/admin/broadcast-defaults/chat", write, `{"enabled":false}`, 200)
	defer func() {
		reset := platform.NewID()
		if err := repo.SetChatEnabled(auditclient.WithProvenance(ctx, reset, "reset-chat-default"), "", reset, true, now); err != nil {
			t.Error(err)
		}
	}()
	nextBroadcast, e := repo.CreateBroadcast(ctx, recordings.BroadcastCreateInput{Title: "Other room", OperationKey: platform.NewID()}, user, now)
	if e != nil {
		t.Fatal(e)
	}
	otherID := nextBroadcast.View.RecordingID
	defer db.Exec("DELETE FROM hhc_web.member_recording WHERE id=$1", otherID)
	for room, want := range map[string]bool{id: true, otherID: false} {
		flag, e := repo.ChatEnabled(ctx, room)
		if e != nil || flag != want {
			t.Fatalf("snapshot %s = %v, %v", room, flag, e)
		}
	}
	admin("PUT", adminURL, write, `{"enabled":false}`, 200)
	admin("GET", adminURL+"/events", read, "", 404)
	admin("POST", adminURL+"/messages", write, body(platform.NewID(), "Closed"), 409)
	admin("PUT", adminURL, write, `{"enabled":true}`, 200)
	official := body(platform.NewID(), "公告")
	admin("POST", adminURL+"/messages", "cms:recordings:write", official, 403)
	admin("POST", adminURL+"/messages", write, strings.TrimSuffix(official, "}")+`,"authorKind":"official"}`, 400)
	admin("POST", adminURL+"/messages", write, official, 201)
	admin("POST", adminURL+"/messages", write, official, 200)
	var auditCount int
	if e = db.QueryRow(`SELECT count(*) FROM hhc_web.cms_audit_event WHERE resource_id=$1 AND actor=$2 AND action='recording.chat.official_message' AND payload_json->>'requestId'=$3`, id, operator, bulletinAuditRequest).Scan(&auditCount); e != nil || auditCount != 1 {
		t.Fatalf("official audit %d: %v", auditCount, e)
	}
	// Read the actual SSE frames while the HTTP lease is active.
	for _, path := range []string{adminURL + "/events", "/api/member/recordings/" + id + "/chat/events"} {
		req, e := http.NewRequest("GET", server.URL+path, nil)
		if e != nil {
			t.Fatal(e)
		}
		trustedBulletinAudit(req, read)
		req.Header.Set("X-HHC-User-ID", operator)
		req.Header.Del("Dapr-Caller-App-Id")
		req.Header.Set(privateServiceCallerHeader, "api-gateway")
		token := "fixture"
		if strings.HasPrefix(path, "/api/admin/") {
			token = "fixture-live"
		}
		req.Header.Set(privateServiceTokenHeader, token)
		res, e := server.Client().Do(req)
		if e != nil {
			t.Fatal(e)
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			t.Fatal(res.Status)
		}
		reader := bufio.NewReader(res.Body)
		var frames []string
		for len(frames) < 3 {
			line, e := reader.ReadString('\n')
			if e != nil {
				res.Body.Close()
				t.Fatal(e)
			}
			if strings.HasPrefix(line, "data: ") {
				frames = append(frames, line)
			}
		}
		res.Body.Close()
		if !strings.Contains(frames[0], `"authorKind":"member"`) || !strings.Contains(frames[2], `"authorKind":"official"`) || !strings.Contains(frames[2], "哈利路亞家教會") || !strings.Contains(frames[2], "/assets/brand/logo.png") || strings.Contains(strings.Join(frames, ""), operator) {
			t.Fatal(frames)
		}
	}
	// A different room's SSE cursor cannot resume this broadcast.
	cursorReq, e := http.NewRequest("GET", server.URL+adminURL+"/events", nil)
	if e != nil {
		t.Fatal(e)
	}
	trustedBulletinAudit(cursorReq, read)
	cursorReq.Header.Set("X-HHC-User-ID", operator)
	cursorReq.Header.Del("Dapr-Caller-App-Id")
	cursorReq.Header.Set(privateServiceCallerHeader, "api-gateway")
	cursorReq.Header.Set(privateServiceTokenHeader, "fixture-live")
	cursorReq.Header.Set("Last-Event-ID", otherID+":1")
	cursorRes, e := server.Client().Do(cursorReq)
	if e != nil {
		t.Fatal(e)
	}
	cursorRes.Body.Close()
	if cursorRes.StatusCode != 409 {
		t.Fatalf("cross-room SSE cursor status %d", cursorRes.StatusCode)
	}
	// Old broadcasts without a room remain off until explicitly enabled.
	if _, e = db.Exec("DELETE FROM hhc_web.recording_chat_room WHERE recording_id=$1", otherID); e != nil {
		t.Fatal(e)
	}
	otherURL := "/api/admin/broadcasts/" + otherID + "/chat"
	if !strings.Contains(admin("GET", otherURL, read, "", 200), `"enabled":false`) {
		t.Fatal("legacy broadcast must be off")
	}
	admin("PUT", otherURL, write, `{"enabled":true}`, 200)
	// Normal account cleanup preserves church authorship while erasing member data.
	if _, e = db.Exec("INSERT INTO hhc_web.recording_chat_mute VALUES($1,$2)", id, user); e != nil {
		t.Fatal(e)
	}
	for account, minCount := range map[string]int64{user: 3, operator: 4} {
		count, remaining, e := postgres.New(db).CleanupWatermarkAccount(ctx, account, platform.NewID())
		if e != nil || remaining != 0 || count < minCount {
			t.Fatalf("cleanup count=%d remaining=%d err=%v", count, remaining, e)
		}
	}
	var remaining int
	if e = db.QueryRow(`SELECT count(*) FROM hhc_web.recording_chat_message WHERE recording_id=$1`, id).Scan(&remaining); e != nil || remaining != 1 {
		t.Fatalf("messages after cleanup %d %v", remaining, e)
	}
	var detached bool
	if e = db.QueryRow(`SELECT account_id IS NULL AND client_message_id IS NULL AND body='公告' AND author_kind='official' FROM hhc_web.recording_chat_message WHERE recording_id=$1`, id).Scan(&detached); e != nil || !detached {
		t.Fatalf("official message after cleanup: %v %v", detached, e)
	}
	events, e := repo.ReadChat(ctx, id, platform.NewID(), -1, false, now)
	if e != nil || len(events) != 1 || events[0].AuthorKind != recordings.ChatOfficial || events[0].AuthorID != "" {
		t.Fatalf("anonymous official read %v %v", events, e)
	}
	admin("PUT", adminURL, write, `{"enabled":false}`, 403)
	denied := httptest.NewTLSServer(handler("deny"))
	defer denied.Close()
	server = denied
	check(original, 404)
}
