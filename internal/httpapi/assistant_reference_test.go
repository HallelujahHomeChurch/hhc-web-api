package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/legal"
	ob "github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
)

const referenceActor = "adf10969-7b52-46af-92d2-251c61263cfa"
const referenceTask = "adf10969-7b52-46af-92d2-251c61263cfb"
const referenceDoc = "adf10969-7b52-46af-92d2-251c61263cfc"

type referenceRepository struct {
	*memberOnlineRepository
	stale bool
}

func (r *referenceRepository) DiscoverOnlineBulletins(_ context.Context, series string, locales []string, offset, limit int, f ob.DiscoveryFilter) (ob.DiscoveryPage, error) {
	r.dataReads++
	issue, rev := 17, int64(5)
	return ob.DiscoveryPage{Total: 1, Items: []ob.DiscoveryItem{{IssueNumber: &issue, OnlineRevision: &rev, IssueID: "ade40969-7b52-46af-92d2-251c61263cfc", DocumentID: referenceDoc, Series: series, ContentLocale: locales[0]}}}, nil
}
func (r *referenceRepository) OpenOnlineBulletin(_ context.Context, issue, series, locale, actor, privacy string, input ob.ReaderAccessInput, now time.Time) (ob.ReaderResponse, error) {
	r.dataReads++
	if input.ClientRequestID != referenceTask || input.Revision == nil || *input.Revision != 5 || actor != referenceActor {
		return ob.ReaderResponse{}, bulletins.ErrInvalid
	}
	doc := ob.MemberDocument{IssueID: issue, Series: series, ContentLocale: locale, DocumentID: referenceDoc, Revision: 5, CanonicalMetadata: ob.CanonicalMetadata{IssueNumber: 17}}
	doc.Content.Pages = []ob.Page{{ID: "cover"}, {ID: "body"}}
	doc.Content.LayoutManifest.Pages = []ob.LayoutPage{{PageID: "cover"}, {PageID: "body", Slots: []ob.Slot{{Fragments: []ob.Fragment{{SentenceID: "one", Start: 2, End: 4}, {SentenceID: "other", Start: 0, End: 2}}}}}}
	doc.Content.Components = []ob.Component{{BodySection: &ob.BodySection{Blocks: []ob.Block{{Sentences: []ob.Sentence{{ID: "one", Spans: []ob.Span{{Text: "前頁合"}, {Text: "成次頁"}}}}}}}}}
	access := ob.ReaderAccess{AccountID: actor, DocumentID: referenceDoc, Series: series, ContentLocale: locale, Revision: 5, CurrentRevision: 5, ReceiptID: "ade40969-7b52-46af-92d2-251c61263cfd", OfflineValidUntil: now.Add(time.Hour)}
	if r.stale {
		access.CurrentRevision++
	}
	return ob.ReaderResponse{Document: doc, Access: access}, nil
}

func TestPrivateAssistantReference(t *testing.T) {
	body := json.RawMessage(`{"schemaVersion":1,"template":"legal.v1","data":{"heroTitle":"Policy","updatedAtLabel":"Updated","updatedAt":"2026年9月30日","intro":"Notice","sections":[{"title":"Purpose","body":["Policy"]}]}}`)
	translations := map[string]legal.Documents{}
	for _, locale := range legal.Locales {
		translations[locale] = legal.Documents{Terms: body, Privacy: body}
	}
	draft := legal.Draft{Scope: legal.Common, TermsVersion: "terms-v1", PrivacyNoticeVersion: "privacy-v1", Translations: translations}
	common, err := legal.BuildSnapshots(draft)
	if err != nil {
		t.Fatal(err)
	}
	draft.Scope = legal.VerifiedMember
	draft.TermsVersion = "member-terms-v1"
	draft.PrivacyNoticeVersion = "member-privacy-v1"
	draft.CommonTermsVersion = "terms-v1"
	draft.CommonPrivacyNoticeVersion = "privacy-v1"
	member, err := legal.BuildSnapshots(draft)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name        string
		want, reads int
	}{
		{"ok", 200, 2}, {"no caller", 404, 0}, {"wrong caller", 401, 0}, {"missing credential", 401, 0}, {"query", 400, 0}, {"not entitled", 404, 0}, {"legal off", 503, 0}, {"not accepted", 428, 0}, {"revoked", 403, 0}, {"stale", 404, 2}, {"missing page", 404, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &referenceRepository{&memberOnlineRepository{protectedAPIRepository: &protectedAPIRepository{apiRepository: &apiRepository{}}}, tc.name == "stale"}
			decision := "allow"
			if tc.name == "not entitled" {
				decision = "deny"
			}
			tokens := map[string]string{"hhc-ai": "test-only"}
			if tc.name == "missing credential" {
				tokens = nil
			}
			h := NewWithContent(bulletins.NewService(repo, time.Now), nil, nil, nil, "api-gateway", "", true).WithBulletinEntitlements(entitlementCheckerStub{decision: decision}).WithPrivateServiceTokens(tokens).WithLegal(legal.NewService(legalGateRepo{common: common[0], member: member[0]}), qualificationStub{allowed: tc.name != "revoked"}).WithMemberLegalEnforcement(tc.name != "legal off", legalCheckStub{accepted: tc.name != "not accepted"})
			h.watermarkPrivacyVersion = "privacy-v1"
			path := "/priv/bulletins/assistant-reference"
			if tc.name == "query" {
				path += "?locale=en"
			}
			page := 2
			if tc.name == "missing page" {
				page++
			}
			data, _ := json.Marshal(bulletinReference{Version: 1, UserID: referenceActor, TaskID: referenceTask, Page: page})
			req := httptest.NewRequest("POST", path, strings.NewReader(string(data)))
			req.Header.Set("Content-Type", "application/json")
			if tc.name != "no caller" {
				req.Header.Set(privateServiceCallerHeader, "hhc-ai")
				req.Header.Set(privateServiceTokenHeader, "test-only")
			}
			if tc.name == "wrong caller" {
				req.Header.Set(privateServiceCallerHeader, "account-api")
			}
			out := httptest.NewRecorder()
			h.Routes().ServeHTTP(out, req)
			result := out.Body.String()
			if out.Code != tc.want || repo.dataReads != tc.reads || out.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(result, "前頁") || strings.Contains(result, "次頁") || strings.Contains(result, "receipt") || strings.Contains(result, "合成") != (out.Code == 200) {
				t.Fatalf("code %d reads %d: %s", out.Code, repo.dataReads, result)
			}
		})
	}
}
