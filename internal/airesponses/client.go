// Package airesponses routes bounded, non-streaming Responses API requests.
// Business schemas, permissions, deadlines and publication remain with callers.
package airesponses

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/responses"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

var ErrUnavailable = errors.New("responses provider unavailable")
var modelName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

type Client struct {
	inference         *inferenceEndpoint
	remote            *privateRoute
	azure, primary    *responses.ResponseService
	deployment, model string
}
type Result struct {
	Body            []byte
	Status          int
	Provider, Model string
}

func validOrigin(u *url.URL) bool {
	return u != nil && u.Hostname() != "" && u.User == nil && (u.EscapedPath() == "" || u.EscapedPath() == "/") && !u.ForceQuery && u.RawQuery == "" && u.Fragment == ""
}

// Use a service directly so the SDK cannot inherit ambient API keys, custom
// headers, project IDs or endpoints from process environment variables.
func service(base string, client *http.Client, options ...option.RequestOption) *responses.ResponseService {
	private := *client
	private.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	s := responses.NewResponseService(append(options, option.WithBaseURL(base), option.WithHTTPClient(&private), option.WithMaxRetries(0))...)
	return &s
}

func Azure(endpoint, deployment, key, policy string, client *http.Client) *Client {
	u, err := url.Parse(endpoint)
	if err != nil || !validOrigin(u) || !modelName.MatchString(deployment) || strings.TrimSpace(key) == "" || strings.ContainsAny(key+policy, "\r\n") {
		return nil
	}
	local := net.ParseIP(u.Hostname()).IsLoopback()
	azure := strings.HasSuffix(u.Hostname(), ".openai.azure.com") ||
		strings.HasSuffix(u.Hostname(), ".services.ai.azure.com") ||
		strings.HasSuffix(u.Hostname(), ".cognitiveservices.azure.com")
	if !local && (!azure || u.Port() != "") {
		return nil
	}
	if u.Scheme != "https" && !(local && u.Scheme == "http" && client != nil) {
		return nil
	}
	if client == nil {
		client = http.DefaultClient
	}
	opts := []option.RequestOption{option.WithHeader("api-key", key)}
	if policy != "" {
		opts = append(opts, option.WithHeader("x-policy-id", policy))
	}
	return &Client{azure: service(strings.TrimRight(endpoint, "/")+"/openai/v1/", client, opts...), deployment: deployment}
}

// WithPrimary requires a forward proxy. Never bypass it or send Azure headers
// through it. The origin and Responses path are fixed by this package.
func (c *Client) WithPrimary(proxy, key, model string) (*Client, error) {
	u, err := url.Parse(proxy)
	if c == nil || err != nil || !validOrigin(u) || (u.Scheme != "http" && u.Scheme != "https") || strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n") || !modelName.MatchString(model) {
		return nil, ErrUnavailable
	}
	standard, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, ErrUnavailable
	}
	tr := standard.Clone()
	tr.Proxy = http.ProxyURL(u)
	tr.MaxConnsPerHost = 4
	tr.DialContext = (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	next := *c
	next.model = model
	next.primary = service("https://api.openai.com/v1/", &http.Client{Transport: tr}, option.WithAPIKey(key))
	return &next, nil
}

func exhausted(result Result) bool {
	if result.Status != http.StatusTooManyRequests {
		return false
	}
	var envelope struct{ Error struct{ Code, Type string } }
	if json.Unmarshal(result.Body, &envelope) != nil {
		return false
	}
	switch envelope.Error.Code {
	case "insufficient_quota", "credit_balance_exhausted", "organization_usage_limit_exceeded", "organization_spend_limit_exceeded", "project_spend_limit_exceeded", "api_key_spend_limit_exceeded":
		return true
	case "":
		return envelope.Error.Type == "insufficient_quota"
	}
	return false
}

// Do preserves the caller's Azure payload. Both attempts share one deadline.
// A rejected quota attempt never counts as a successful inference.
func (c *Client) Do(ctx context.Context, body []byte, max int64) (Result, error) {
	if c == nil || max <= 0 || max > 4<<20 {
		return Result{}, ErrUnavailable
	}
	if c.remote != nil {
		return c.remote.do(ctx, body, max)
	}
	if c.primary != nil {
		var payload map[string]json.RawMessage
		if json.Unmarshal(body, &payload) != nil || string(payload["store"]) != "false" || string(payload["background"]) != "false" {
			return Result{}, ErrUnavailable
		}
		payload["model"], _ = json.Marshal(c.model)
		raw, err := json.Marshal(payload)
		if err != nil {
			return Result{}, ErrUnavailable
		}
		result, err := call(ctx, c.primary, raw, max, "openai", c.model)
		if err != nil || !exhausted(result) || ctx.Err() != nil {
			return result, err
		}
	}
	return call(ctx, c.azure, body, max, "azure-openai", c.deployment)
}

func call(ctx context.Context, svc *responses.ResponseService, body []byte, max int64, provider, model string) (Result, error) {
	result := Result{Provider: provider, Model: model}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	started := time.Now()
	defer func() {
		// Provider accounting excludes prompts, deployment URLs, IDs and raw errors.
		span := trace.SpanFromContext(ctx)
		if !span.IsRecording() {
			return
		}
		var envelope struct {
			Usage struct {
				Input  int64 `json:"input_tokens"`
				Output int64 `json:"output_tokens"`
			}
		}
		_ = json.Unmarshal(result.Body, &envelope)
		span.AddEvent("responses.attempt", trace.WithAttributes(
			attribute.String("provider", provider),
			attribute.Int("status", result.Status),
			attribute.Bool("quota_exhausted", exhausted(result)),
			attribute.Int64("input_tokens", envelope.Usage.Input),
			attribute.Int64("output_tokens", envelope.Usage.Output),
			attribute.Int64("duration_ms", time.Since(started).Milliseconds()),
		))
	}()
	// Bound even error bodies before the SDK reads or decodes them.
	limit := option.WithMiddleware(func(r *http.Request, next option.MiddlewareNext) (*http.Response, error) {
		res, err := next(r)
		if err != nil {
			return nil, err
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, max+1))
		if err != nil || int64(len(data)) > max {
			return nil, ErrUnavailable
		}
		result.Body, result.Status = data, res.StatusCode
		res.Body = io.NopCloser(bytes.NewReader(data))
		return res, nil
	})
	var raw *http.Response
	_, err := svc.New(ctx, responses.ResponseNewParams{}, option.WithRequestBody("application/json", body), option.WithResponseBodyInto(&raw), limit)
	if raw != nil && raw.Body != nil {
		raw.Body.Close()
	}
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if result.Status == 0 || err != nil && result.Status < 400 {
		return result, ErrUnavailable
	}
	return result, nil
}

func (c *Client) Deployment() string { return c.deployment }
