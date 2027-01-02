package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/google/uuid"
)

type bulletinReference struct {
	Version int    `json:"v"`
	UserID  string `json:"userId"`
	TaskID  string `json:"taskId"`
	Issue   *int   `json:"issue,omitempty"`
	Page    int    `json:"page"`
}

func referenceID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && parsed.String() == id
}

// Only the private assistant service can assert the owner of a live personal task.
// Reuse the reader's entitlement, legal, publication and access receipt checks.
func (h *Handler) assistantReference(w http.ResponseWriter, r *http.Request) {
	var input bulletinReference
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if r.URL.RawQuery != "" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-HHC-User-ID") != "" ||
		dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || input.Version != 1 || !referenceID(input.UserID) || !referenceID(input.TaskID) || input.Page < 1 || input.Page > 40 || (input.Issue != nil && (*input.Issue < 1 || *input.Issue > 2147483647)) {
		writeError(w, 400, "invalid_request", "The request is invalid.")
		return
	}
	if !h.memberLegalEnforcement {
		writeError(w, 503, "authorization_unavailable", "Authorization is unavailable.")
		return
	}
	ctx := context.WithValue(r.Context(), principalKey{}, principal{UserID: input.UserID, ActorType: "user"})
	h.requireOnlineBulletinEntitlement(func(w http.ResponseWriter, r *http.Request) {
		h.readAssistantPage(w, r, input)
	})(w, r.WithContext(ctx))
}

func (h *Handler) readAssistantPage(w http.ResponseWriter, r *http.Request, input bulletinReference) {
	const series, locale = "general", "zh-Hant"
	found, err := h.service.DiscoverOnline(r.Context(), series, []string{locale}, 0, 1, onlinebulletins.DiscoveryFilter{Mode: "online", IssueNumber: input.Issue})
	if err != nil {
		memberOnlineError(w, r, err)
		return
	}
	if len(found.Items) != 1 || (input.Issue != nil && found.Total != 1) {
		bulletinNotFound(w, r)
		return
	}
	item := found.Items[0]
	if item.Series != series || item.ContentLocale != locale || !referenceID(item.DocumentID) || !referenceID(item.IssueID) || item.IssueNumber == nil || *item.IssueNumber <= 0 || (input.Issue != nil && *item.IssueNumber != *input.Issue) || item.OnlineRevision == nil || *item.OnlineRevision <= 0 {
		bulletinNotFound(w, r)
		return
	}
	// A recheck keeps its original request ID and cannot silently change editions.
	opened, err := h.service.OpenOnline(r.Context(), item.IssueID, series, locale, input.UserID, h.watermarkPrivacyVersion, onlinebulletins.ReaderAccessInput{Revision: item.OnlineRevision, ClientRequestID: input.TaskID})
	if err != nil {
		memberOnlineError(w, r, err)
		return
	}
	d, a := opened.Document, opened.Access
	if d.MetadataSyncPending || d.Series != series || d.ContentLocale != locale || d.IssueID != item.IssueID || d.DocumentID != item.DocumentID || d.CanonicalMetadata.IssueNumber != *item.IssueNumber || d.Revision != *item.OnlineRevision ||
		a.Series != series || a.ContentLocale != locale || a.AccountID != input.UserID || a.DocumentID != d.DocumentID || !referenceID(a.ReceiptID) || a.CurrentRevision != d.Revision || a.Revision != d.Revision || !a.OfflineValidUntil.After(time.Now()) {
		bulletinNotFound(w, r)
		return
	}
	text := memberPageExcerpt(d, input.Page)
	if text == "" {
		bulletinNotFound(w, r)
		return
	}
	writeData(w, 200, map[string]any{"v": 1, "userId": input.UserID, "taskId": input.TaskID, "documentId": d.DocumentID, "revision": d.Revision, "issue": *item.IssueNumber, "page": input.Page, "text": text}, nil)
}

// Use only rendered title fields and body paragraphs. Never copy hymn components,
// contributors, media, source documents, or a sentence's continuation on another page.
func memberPageExcerpt(d onlinebulletins.MemberDocument, n int) string {
	c := d.Content
	if n < 1 || n > len(c.Pages) || n > len(c.LayoutManifest.Pages) {
		return ""
	}
	page := c.LayoutManifest.Pages[n-1]
	if page.PageID == "" || page.PageID != c.Pages[n-1].ID {
		return ""
	}
	var out []string
	for _, slot := range page.FixedSlots {
		switch slot.Element {
		case "title":
			out = append(out, d.CanonicalMetadata.Title)
		case "subtitle":
			out = append(out, d.CanonicalMetadata.Subtitle)
		}
	}
	texts := map[string][]rune{}
	for _, component := range c.Components {
		if component.BodySection == nil || component.HymnLyrics != nil {
			continue
		}
		for _, block := range component.BodySection.Blocks {
			for _, sentence := range block.Sentences {
				var text strings.Builder
				for _, span := range sentence.Spans {
					text.WriteString(span.Text)
				}
				texts[sentence.ID] = []rune(text.String())
			}
		}
	}
	for _, slot := range page.Slots {
		for _, fragment := range slot.Fragments {
			text, ok := texts[fragment.SentenceID]
			if !ok {
				continue
			}
			if fragment.Start < 0 || fragment.End <= fragment.Start || fragment.End > len(text) {
				return ""
			}
			out = append(out, string(text[fragment.Start:fragment.End]))
		}
	}
	result := []rune(strings.Join(strings.Fields(strings.Join(out, " ")), " "))
	return string(result[:min(240, len(result))])
}
