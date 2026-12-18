package airesponses

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

var privateOwner = map[string]string{"EVALUATION": "EVAL", "TRANSLATION": "CMS", "SUMMARY": "CMS", "RECOGNITION": "PDF", "CLASSIFICATION": "PDF", "ASSISTANT": "ASSISTANT"}
var privateHost = regexp.MustCompile(`^hhc-ai-api\.internal(\.[a-z0-9-]+\.[a-z0-9-]+\.azurecontainerapps\.io)?$`)
var privateToken = regexp.MustCompile(`^[a-zA-Z0-9_.~-]{32,256}$`)

// RecognitionRoute is an explicit opt-in from clients that can distinguish
// a rolling primary from the pinned Azure deployment in their receipts.
const RecognitionRoute = "terra-v2"

type privateRoute struct {
	recognition               bool
	client                    *http.Client
	endpoint, token, revision string
}

func PrivateEnabled(get func(string) string, caller string) bool {
	return get("HHC_AI_URL") != "" || get("HHC_AI_"+caller+"_TOKEN") != ""
}
func privateClient(get func(string) string, work string) (*Client, error) {
	owner := privateOwner[work]
	origin := get("HHC_AI_URL")
	u, e := url.Parse(origin)
	token := get("HHC_AI_" + owner + "_TOKEN")
	if owner == "" || e != nil || !validOrigin(u) || !privateHost.MatchString(u.Host) || u.Scheme != "https" || !privateToken.MatchString(token) {
		return nil, ErrUnavailable
	}
	tr, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, ErrUnavailable
	}
	transport := tr.Clone()
	transport.Proxy = nil
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	endpoint := strings.TrimRight(origin, "/") + "/priv/v1/" + strings.ToLower(work) + "/responses"
	route := &privateRoute{recognition: work == "RECOGNITION", client: client, endpoint: endpoint, token: token}
	if work == "EVALUATION" {
		route.revision = get("HHC_AI_EVAL_MODEL")
		if !modelName.MatchString(route.revision) {
			return nil, ErrUnavailable
		}
	}
	return &Client{deployment: "private", remote: route}, nil
}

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

func privateRequestID(ctx context.Context) string {
	job, _ := ctx.Value(reviewJobKey{}).(string)
	pass, ok := ctx.Value(reviewPassKey{}).(int)
	if job == "" || !ok {
		return uuid.NewString()
	}
	// The job ID already carries random entropy. Domain-separate the two
	// streams and encode the resulting bits in the service UUIDv4 envelope.
	sum := sha256.Sum256([]byte("hhc.review.v1/" + job + "/" + strconv.Itoa(pass)))
	id := uuid.UUID(sum[:16])
	id[6] = id[6]&15 | 64
	id[8] = id[8]&63 | 128
	return id.String()
}

// The private service owns all provider decisions. Do not forward caller
// headers, retry, or make a second request after an ambiguous result.
func (p *privateRoute) do(ctx context.Context, body []byte, max int64) (Result, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", p.endpoint, bytes.NewReader(body))
	if err != nil {
		return Result{}, ErrUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("X-Request-ID", privateRequestID(ctx))
	if p.recognition {
		req.Header.Set("X-AI-Recognition-Route", RecognitionRoute)
	}
	if p.revision != "" {
		req.Header.Set("X-AI-Expected-Revision", p.revision)
	}
	res, err := p.client.Do(req)
	if err != nil {
		return Result{}, ErrUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return Result{Status: res.StatusCode, Provider: "hhc-ai-api", Model: "private"}, ErrUnavailable
	}
	provider := res.Header.Get("X-AI-Provider")
	model := res.Header.Get("X-AI-Model")
	if (provider != "openai" && provider != "azure") || !modelName.MatchString(model) {
		return Result{}, ErrUnavailable
	}
	if provider == "azure" {
		provider = "azure-openai"
	}
	data, e := io.ReadAll(io.LimitReader(res.Body, max+1))
	if e != nil || int64(len(data)) > max {
		return Result{}, ErrUnavailable
	}
	return Result{Status: 200, Body: data, Provider: provider, Model: model}, nil
}
