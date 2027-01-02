package translation

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
	"time"
)

var (
	ErrInvalidRequest    = errors.New("invalid translation request")
	ErrNotFound          = errors.New("translation source not found")
	ErrTranslationExists = errors.New("translation already exists")
	ErrVersionMismatch   = errors.New("translation source version mismatch")
	ErrRateLimited       = errors.New("translation rate limited")
	ErrAudit             = errors.New("translation audit failed")
	ErrInternal          = errors.New("translation internal error")
)

type RateLimitError struct {
	RetryAfter time.Duration
}

func (e *RateLimitError) Error() string { return ErrRateLimited.Error() }
func (e *RateLimitError) Unwrap() error { return ErrRateLimited }

type Reservation struct {
	Actor                 string
	ResourceType          string
	ResourceID            string
	SourceVersion         int64
	TargetLocale          string
	Now                   time.Time
	ActorMinuteLimit      int
	DeploymentMinuteLimit int
	ActorDailyLimit       int
	DeploymentDailyLimit  int
	Cooldown              time.Duration
}

type Request struct {
	Purpose      string
	Module       string
	SourceLocale string
	TargetLocale string
	Fields       map[string]string
}

type Result struct {
	Revision, RequestID, AttemptID string
	Usage                          *airesponses.Usage
	Provider, Deployment           string
	Fields                         map[string]string
	TitleRule                      *TitleRuleResult
}

type TitleRuleResult struct {
	Kind               string `json:"kind"`
	Sequence           string `json:"sequence"`
	SourceQualifier    string `json:"sourceQualifier"`
	LocalizedQualifier string `json:"localizedQualifier"`
	SourceEventName    string `json:"sourceEventName"`
	LocalizedEventName string `json:"localizedEventName"`
}

type Generator interface {
	Generate(context.Context, Request) (Result, error)
}

type SavedSource struct {
	ResourceID       string            `json:"resourceId"`
	SourceLocale     string            `json:"sourceLocale"`
	Channel          string            `json:"channel"`
	Version          int64             `json:"version"`
	Fields           map[string]string `json:"fields"`
	AvailableLocales []string          `json:"availableLocales"`
}

type SavedSourceLoader interface {
	GetTranslationSource(context.Context, string, string) (SavedSource, error)
}

type PreviewRequest struct {
	Module          string
	ResourceID      string
	SourceLocale    string
	TargetLocale    string
	Fields          map[string]string
	ExpectedVersion int64
	Actor           string
	ReplaceExisting bool
}

type Preview struct {
	SourceLocale      string            `json:"sourceLocale"`
	TargetLocale      string            `json:"targetLocale"`
	SourceVersion     int64             `json:"sourceVersion"`
	Translation       map[string]string `json:"translation"`
	BodyJSON          json.RawMessage   `json:"bodyJson,omitempty"`
	SourceHash        string            `json:"sourceHash,omitempty"`
	RetryAfterSeconds int64             `json:"retryAfterSeconds"`
}

type AuditEvent struct {
	Revision, RequestID, AttemptID string
	Action                         string
	ResourceType                   string
	ResourceID                     string
	Actor                          string
	SourceVersion                  int64
	SourceLocale                   string
	TargetLocale                   string
	Provider                       string
	Deployment                     string
	PromptVersion                  string
	CharacterCount                 int
	Duration                       time.Duration
	Outcome                        string
	CreatedAt                      time.Time
}
