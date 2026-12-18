package main

import (
	"context"
	"log/slog"
	"strconv"
	"strings"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/airesponses"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/postgres"
	"github.com/HallelujahHomeChurch/hhc-web-api/internal/staffassistant"
)

// An incomplete or disabled assistant never prevents ordinary CMS startup.
func configuredAssistant(getenv func(string) string, repo *postgres.Repository) *staffassistant.SuggestionService {
	if getenv("STAFF_ASSISTANT_ENABLED") != "true" || (getenv("STAFF_ASSISTANT_REGISTRATION_ENABLED") != "true" && getenv("STAFF_ASSISTANT_CONSOLE_ENABLED") != "true") {
		return nil
	}
	limit := func(k string) int {
		v, err := strconv.ParseInt(getenv("STAFF_ASSISTANT_"+k), 10, 32)
		if err != nil {
			return 0
		}
		return int(v)
	}
	minute, day, month := limit("PER_MINUTE"), limit("PER_DAY"), limit("MONTHLY_LIMIT")
	policy := strings.TrimSpace(getenv("STAFF_ASSISTANT_AZURE_POLICY"))
	endpoint := getenv("STAFF_ASSISTANT_AZURE_ENDPOINT")
	azure := airesponses.Azure(endpoint, getenv("STAFF_ASSISTANT_AZURE_DEPLOYMENT"), getenv("STAFF_ASSISTANT_AZURE_API_KEY"), policy, nil)
	assistantEnv := func(k string) string {
		if k == "HHC_AI_URL" && getenv("HHC_AI_ASSISTANT_URL") != "" {
			return getenv("HHC_AI_ASSISTANT_URL")
		}
		return getenv(k)
	}
	client, err := azure.OptIn(assistantEnv, "ASSISTANT")
	if err != nil || (!airesponses.PrivateEnabled(assistantEnv, "ASSISTANT") && (policy == "" || !strings.HasPrefix(endpoint, "https://"))) || minute < 1 || day < 1 || month < 1 || repo == nil {
		slog.Warn("staff assistant unavailable: incomplete configuration")
		return nil
	}
	return &staffassistant.SuggestionService{
		Client: client,
		Reserve: func(ctx context.Context, actor string) error {
			return repo.ReserveAssistant(ctx, actor, minute, day, month)
		},
		Audit: func(e staffassistant.Event) {
			slog.Info("staff assistant", "action", e.Action, "outcome", e.Outcome, "duration_ms", e.Elapsed.Milliseconds())
		},
	}
}
