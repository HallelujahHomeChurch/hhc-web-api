package airesponses

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Exact reviewed origin pin, including scheme and host. A different environment
// needs a coordinated release. No discovery, proxy, redirects or bearer fallback.
const originPin = "fb5dcf1d2e6c833f5516c17283a32dff5b0e78bb5f6a42013b20522f2632cd46"

var (
	ErrUnknown  = errors.New("inference outcome unknown")
	ErrReplay   = errors.New("inference requires reconciliation")
	ErrLimited  = errors.New("inference purpose limited")
	allowedName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	credential  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	imageData   = regexp.MustCompile(`^data:image/(png|jpeg|webp);base64,[A-Za-z0-9+/]+={0,2}$`)
)

var ErrUnavailable = errors.New("private inference unavailable")

type Client struct{ inference *inferenceEndpoint }
type reviewJobKey struct{}
type reviewPassKey struct{}

// WithReviewJob binds the two independent PDF verification passes to the
// durable job, never to the worker lease or retry number.
func WithReviewJob(ctx context.Context, job string) context.Context {
	return context.WithValue(ctx, reviewJobKey{}, job)
}

func WithReviewPass(ctx context.Context, pass int) context.Context {
	return context.WithValue(ctx, reviewPassKey{}, pass)
}

type inferenceEndpoint struct {
	url, purpose, token, revision string
	client                        *http.Client
}
type Schema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
}
type Input struct {
	Text            string   `json:"text"`
	Instructions    string   `json:"instructions,omitempty"`
	Images          []string `json:"images,omitempty"`
	MaxOutputTokens int      `json:"maxOutputTokens,omitempty"`
	ResponseSchema  *Schema  `json:"responseSchema,omitempty"`
}
type Usage struct {
	InputTokens     int64 `json:"inputTokens"`
	OutputTokens    int64 `json:"outputTokens"`
	ReasoningTokens int64 `json:"reasoningTokens,omitempty"`
}
type Cost struct {
	Currency string `json:"currency"`
	Micros   int64  `json:"micros"`
}
type Receipt struct {
	V         int    `json:"v"`
	RequestID string `json:"requestId"`
	Purpose   string `json:"purpose"`
	AttemptID string `json:"attemptId"`
	Provider  string `json:"provider"`
	Model     string `json:"model"`
	Revision  string `json:"revision"`
	Route     string `json:"route"`
	Outcome   string `json:"outcome"`
	Usage     *Usage `json:"usage"`
	Cost      *Cost  `json:"cost"`
}
type Inference struct {
	V        int       `json:"v"`
	Output   string    `json:"output"`
	Receipts []Receipt `json:"receipts"`
}

var purposes = []string{"translation", "summary", "recognition", "classification", "evaluation", "translation-eval"}

func prefix(purpose string) string {
	return "HHC_AI_" + strings.ToUpper(strings.ReplaceAll(purpose, "-", "_"))
}
func New(getenv func(string) string, purpose string) (*Client, error) {
	if getenv == nil {
		return nil, ErrUnavailable
	}
	for _, key := range []string{"OPENAI_API_KEY", "AZURE_OPENAI_API_KEY", "AZURE_OPENAI_ENDPOINT", "CMS_OPENAI_API_KEY", "HHC_AI_CMS_TOKEN", "HHC_AI_PDF_TOKEN", "HHC_AI_ASSISTANT_TOKEN", "STAFF_ASSISTANT_AZURE_API_KEY"} {
		if getenv(key) != "" {
			return nil, ErrUnavailable
		}
	}
	origin := getenv("HHC_AI_URL")
	if fmt.Sprintf("%x", sha256.Sum256([]byte(origin))) != originPin {
		return nil, ErrUnavailable
	}
	var token string
	seen := map[string]bool{}
	for _, key := range purposes {
		secret := getenv(prefix(key) + "_TOKEN")
		if secret == "" {
			continue
		}
		if !credential.MatchString(secret) || seen[secret] {
			return nil, ErrUnavailable
		}
		seen[secret] = true
		if key == purpose {
			token = secret
		}
	}
	if token == "" {
		return nil, ErrUnavailable
	}
	revision := ""
	if purpose == "evaluation" || purpose == "translation-eval" {
		revision = getenv(prefix(purpose) + "_REVISION")
		if !allowedName.MatchString(revision) {
			return nil, ErrUnavailable
		}
	}
	transport := &http.Transport{TLSHandshakeTimeout: 10 * time.Second, IdleConnTimeout: 60 * time.Second, MaxConnsPerHost: 8, ForceAttemptHTTP2: true}
	httpClient := &http.Client{Transport: transport, Timeout: 3 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Client{inference: &inferenceEndpoint{url: origin + "/priv/inference/v1", purpose: purpose, token: token, revision: revision, client: httpClient}}, nil
}

// OperationID depends only on immutable business coordinates. Pass a durable
// job or intent ID plus the stage, page, pass and revision as applicable.
func OperationID(parts ...string) string {
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	data, _ := json.Marshal(parts)
	digest := sha256.Sum256(append([]byte("cms.operation.v1/"), data...))
	id := uuid.UUID(digest[:16])
	id[6] = id[6]&15 | 64
	id[8] = id[8]&63 | 128
	return id.String()
}
func validID(raw string) bool {
	id, err := uuid.Parse(raw)
	return err == nil && id.Version() == 4 && id.Variant() == uuid.RFC4122 && id.String() == raw
}
func (in Input) valid() bool {
	if in.Text == "" || !utf8.ValidString(in.Text) || !utf8.ValidString(in.Instructions) || len(in.Images) > 8 || in.MaxOutputTokens < 0 {
		return false
	}
	for _, s := range []string{in.Text, in.Instructions} {
		units := 0
		for _, r := range s {
			units++
			if r > 0xffff {
				units++
			}
			if units > 1_000_000 {
				return false
			}
		}
	}
	for _, img := range in.Images {
		if len(img) > 24_000_000 || !imageData.MatchString(img) {
			return false
		}
	}
	if s := in.ResponseSchema; s != nil {
		var schema map[string]json.RawMessage
		if !allowedName.MatchString(s.Name) || json.Unmarshal(s.Schema, &schema) != nil || schema == nil {
			return false
		}
	}
	return true
}

// Null usage and cost mean unknown, never a zero-value estimate. Reject
// missing accounting fields before decoding into Go numeric zero values.
func validAccounting(raw []byte) bool {
	var payload struct {
		Receipts []map[string]json.RawMessage `json:"receipts"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Receipts == nil {
		return false
	}
	for _, r := range payload.Receipts {
		for key, fields := range map[string][]string{"cost": {"currency", "micros"}, "usage": {"inputTokens", "outputTokens"}} {
			if string(r[key]) == "null" {
				continue
			}
			var values map[string]json.RawMessage
			if json.Unmarshal(r[key], &values) != nil {
				return false
			}
			for _, field := range fields {
				if values[field] == nil || string(values[field]) == "null" {
					return false
				}
			}
			if v, ok := values["reasoningTokens"]; ok && string(v) == "null" {
				return false
			}
		}
	}
	return true
}
func (p *inferenceEndpoint) validReceipts(id string, receipts []Receipt) bool {
	if len(receipts) > 8 || p.revision != "" && len(receipts) > 1 {
		return false
	}
	attempts := map[string]bool{}
	for i, r := range receipts {
		if r.V != 1 || r.RequestID != id || r.Purpose != p.purpose || !validID(r.AttemptID) || attempts[r.AttemptID] ||
			!allowedName.MatchString(r.Model) || !allowedName.MatchString(r.Revision) || p.revision != "" && r.Revision != p.revision ||
			r.Provider != "openai" && r.Provider != "azure" || i == 0 && r.Route != "primary" || i > 0 && r.Route != "fallback" ||
			i < len(receipts)-1 && r.Outcome != "failed" || r.Outcome != "failed" && r.Outcome != "succeeded" && r.Outcome != "unknown" ||
			r.Usage != nil && (r.Usage.InputTokens < 0 || r.Usage.OutputTokens < 0 || r.Usage.ReasoningTokens < 0 || r.Usage.ReasoningTokens > r.Usage.OutputTokens) ||
			r.Cost != nil && (r.Cost.Currency != "USD" || r.Cost.Micros < 0 || r.Outcome == "unknown") {
			return false
		}
		attempts[r.AttemptID] = true
	}
	return true
}
func (c *Client) Infer(ctx context.Context, id string, input Input, max int64) (Inference, error) {
	if c == nil || c.inference == nil || !validID(id) || !input.valid() || max <= 0 || max > 4<<20 {
		return Inference{}, ErrUnavailable
	}
	p := c.inference
	data, err := json.Marshal(struct {
		V                int    `json:"v"`
		RequestID        string `json:"requestId"`
		Purpose          string `json:"purpose"`
		ExpectedRevision string `json:"expectedRevision,omitempty"`
		Input            Input  `json:"input"`
	}{1, id, p.purpose, p.revision, input})
	if err != nil || len(data) > 32<<20 {
		return Inference{}, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(data))
	if err != nil {
		return Inference{}, ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-HHC-AI-Purpose", p.purpose)
	req.Header.Set("X-HHC-AI-Service-Token", p.token)
	res, err := p.client.Do(req)
	if err != nil {
		return Inference{}, ErrUnknown
	}
	defer res.Body.Close()
	limit := max*6 + (64 << 10)
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(raw)) > limit || !utf8.Valid(raw) {
		return Inference{}, ErrUnknown
	}
	var out Inference
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&out) != nil || decoder.Decode(new(any)) != io.EOF || !validAccounting(raw) || !p.validReceipts(id, out.Receipts) {
		return Inference{}, ErrUnknown
	}
	if res.StatusCode != http.StatusOK {
		out.Output = ""
		switch res.StatusCode {
		case http.StatusConflict:
			return out, ErrReplay
		case http.StatusTooManyRequests:
			return out, ErrLimited
		case http.StatusServiceUnavailable:
			return out, ErrUnknown
		default:
			return Inference{}, ErrUnavailable
		}
	}
	if out.V != 1 || out.Output == "" || int64(len(out.Output)) > max || len(out.Receipts) == 0 || out.Receipts[len(out.Receipts)-1].Outcome != "succeeded" {
		return Inference{}, ErrUnknown
	}
	return out, nil
}

// RequestID binds a request to the durable review job and pass selected by its caller.
// Pages and operations within a pass must supply their own stable coordinates.
func RequestID(ctx context.Context, parts ...string) string {
	job, _ := ctx.Value(reviewJobKey{}).(string)
	if job == "" {
		return ""
	}
	pass, hasPass := ctx.Value(reviewPassKey{}).(int)
	stage := "job"
	if hasPass {
		stage = "pass/" + strconv.Itoa(pass)
	}
	return OperationID(append([]string{job, stage}, parts...)...)
}
