package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/bulletins"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/onlinebulletins"
	"github.com/google/uuid"
)

func (h *Handler) adminOnlineHistoryImport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := r.PathValue("issueID")
	if r.PathValue("series") != "general" || r.PathValue("contentLocale") != "zh-Hant" {
		handleError(w, bulletins.ErrNotFound)
		return
	}
	if uuid.Validate(id) != nil || r.URL.RawQuery != "" || r.URL.ForceQuery {
		handleError(w, bulletins.ErrInvalid)
		return
	}
	expected, ok := onlineIfMatch(w, r)
	if !ok {
		return
	}
	var input onlinebulletins.HistoryDraftInput
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil || !decodeHistoryDraft(raw, &input) || !input.Valid() ||
		(input.FailedJobID == "" && expected != 0) || (input.FailedJobID != "" && expected != 1) {
		handleError(w, bulletins.ErrInvalid)
		return
	}
	issue, err := h.service.GetIssue(r.Context(), id)
	if err != nil {
		handleError(w, err)
		return
	}
	if issue.Version != input.CanonicalVersion {
		h.onlineWriteError(w, r, bulletins.ErrPrecondition)
		return
	}
	src := input.Source
	if issue.Status != "published" || issue.IssueNumber == nil || *issue.IssueNumber != src.Number || issue.IssueDate != src.Date {
		handleError(w, bulletins.ErrConflict)
		return
	}
	var assetID string
	for _, edition := range issue.Versions {
		if edition.Series == "general" && edition.Locale == "zh-Hant" && edition.Status == "published" {
			assetID = edition.PDFAssetID
			break
		}
	}
	if assetID != src.AssetID {
		handleError(w, bulletins.ErrConflict)
		return
	}
	if h.uploads == nil {
		handleError(w, assetclient.ErrUnavailable)
		return
	}
	asset, err := h.uploads.Get(r.Context(), assetID)
	if errors.Is(err, assetclient.ErrUnavailable) {
		handleError(w, err)
		return
	}
	if err != nil || !validOnlineSource(asset, issue.ID, assetID) {
		handleError(w, bulletins.ErrNotFound)
		return
	}
	if asset.ChecksumSHA256 != src.SHA {
		handleError(w, bulletins.ErrConflict)
		return
	}
	result, err := h.service.ImportHistoryDraft(r.Context(), id, input, actor(r))
	if err != nil {
		h.onlineWriteError(w, r, err)
		return
	}
	if result.Version > 0 {
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, result.Version))
	}
	status := http.StatusAccepted
	if result.DryRun || result.Replay {
		status = http.StatusOK
	}
	writeData(w, status, result, nil)
}

// Reject ambiguous plan inputs before binding. encoding/json otherwise accepts
// case aliases, duplicate keys, omitted zero-valued fields and primitive nulls.
func decodeHistoryDraft(raw []byte, in *onlinebulletins.HistoryDraftInput) bool {
	if !utf8.Valid(raw) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if !historyShape(dec, reflect.TypeOf(*in)) {
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		return false
	}
	if json.Unmarshal(raw, in) != nil {
		return false
	}
	for _, component := range in.Components {
		switch component.Type {
		case "announcements", "backSummary", "victoriesAndPrayers":
			if component.Items == nil {
				return false
			}
		default:
			if component.Items != nil {
				return false
			}
		}
	}
	return true
}

func historyShape(dec *json.Decoder, t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	token, err := dec.Token()
	if err != nil || token == nil {
		return false
	}
	switch t.Kind() {
	case reflect.Struct:
		if token != json.Delim('{') {
			return false
		}
		seen := uint64(0)
		for dec.More() {
			key, err := dec.Token()
			if err != nil || key == "source" || key == "illustrations" {
				return false
			}
			found := false
			for i := 0; i < t.NumField(); i++ {
				f := t.Field(i)
				name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
				if name != key {
					continue
				}
				bit := uint64(1) << i
				if seen&bit != 0 || !historyShape(dec, f.Type) {
					return false
				}
				seen |= bit
				found = true
				break
			}
			if !found {
				return false
			}
		}
		for i := 0; i < t.NumField(); i++ {
			if seen&(uint64(1)<<i) == 0 && !strings.Contains(t.Field(i).Tag.Get("json"), ",omitempty") {
				return false
			}
		}
		end, e := dec.Token()
		return e == nil && end == json.Delim('}')
	case reflect.Slice:
		if token != json.Delim('[') {
			return false
		}
		for count := 0; dec.More(); count++ {
			if count >= 50000 || !historyShape(dec, t.Elem()) {
				return false
			}
		}
		end, e := dec.Token()
		return e == nil && end == json.Delim(']')
	default:
		if s, ok := token.(string); ok && (s == "" || strings.ContainsRune(s, utf8.RuneError)) {
			return false
		}
		_, compound := token.(json.Delim)
		return !compound
	}
}

func (h *Handler) adminOnlineHistoryRelease(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := r.PathValue("issueID")
	if r.PathValue("series") != "general" || r.PathValue("contentLocale") != "zh-Hant" {
		handleError(w, bulletins.ErrNotFound)
		return
	}
	if uuid.Validate(id) != nil || r.URL.RawQuery != "" || r.URL.ForceQuery {
		handleError(w, bulletins.ErrInvalid)
		return
	}
	expected, ok := onlineIfMatch(w, r)
	if !ok {
		return
	}
	var input onlinebulletins.HistoryReleaseInput
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err != nil || expected < 1 || !utf8.Valid(raw) || !historyShape(dec, reflect.TypeOf(input)) || json.Unmarshal(raw, &input) != nil || !input.Valid() {
		handleError(w, bulletins.ErrInvalid)
		return
	}
	if input.Action != "withdraw" {
		issue, err := h.service.GetIssue(r.Context(), id)
		if err != nil {
			handleError(w, err)
			return
		}
		if issue.Version != input.CanonicalVersion {
			h.onlineWriteError(w, r, bulletins.ErrPrecondition)
			return
		}
		var assetID string
		for _, edition := range issue.Versions {
			if edition.Series == "general" && edition.Locale == "zh-Hant" && edition.Status == "published" {
				assetID = edition.PDFAssetID
				break
			}
		}
		if assetID == "" {
			handleError(w, bulletins.ErrConflict)
			return
		}
		if h.uploads == nil {
			handleError(w, assetclient.ErrUnavailable)
			return
		}
		asset, err := h.uploads.Get(r.Context(), assetID)
		if errors.Is(err, assetclient.ErrUnavailable) {
			handleError(w, err)
			return
		}
		if err != nil || !validOnlineSource(asset, issue.ID, assetID) {
			handleError(w, bulletins.ErrNotFound)
			return
		}
		if asset.ChecksumSHA256 != input.SourceChecksum {
			handleError(w, bulletins.ErrConflict)
			return
		}

		for _, locale := range []string{"zh-Hant", "zh-Hans"} {
			if input.Review != nil && input.Review.Locale != locale {
				continue
			}
			if locale == "zh-Hans" && input.Action == "convert" {
				break
			}
			state, err := h.service.OnlineState(r.Context(), id, "general", locale)
			if err != nil {
				h.onlineWriteError(w, r, err)
				return
			}
			if state.Local == nil || state.CanonicalVersion != input.CanonicalVersion || (locale == "zh-Hant" && state.Version != expected) || (locale == "zh-Hans" && state.Version != input.TargetVersion) {
				h.onlineWriteError(w, r, bulletins.ErrPrecondition)
				return
			}
			// The repository checks the immutable human or delegated evidence under lock.
			if proof := input.Review; proof != nil {
				local := state.Local
				if state.Confirmed || state.IncomingRevision != nil || state.PublishedRevision != nil || state.MetadataSyncPending || len(local.ReviewIssues) > 0 ||
					local.Revision != proof.Revision || len(local.Document.Pages) != proof.PageCount || local.Document.LayoutManifest.ContentHash != proof.ContentHash ||
					local.Document.LayoutManifest.LayoutValidationHash != proof.LayoutValidationHash {
					handleError(w, bulletins.ErrConflict)
					return
				}
			}
			if err := h.hydrateBulletinIllustrations(r.Context(), id, state.Local.Document.Components, nil); err != nil {
				handleError(w, err)
				return
			}
		}
	}
	out, err := h.service.HistoryRelease(r.Context(), id, expected, input, actor(r))
	if err != nil {
		h.onlineWriteError(w, r, err)
		return
	}
	writeData(w, http.StatusOK, out, nil)
}
