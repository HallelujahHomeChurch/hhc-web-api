package main

import (
	"testing"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/postgres"
)

func TestAssistantConsoleDoesNotDependOnRegistration(t *testing.T) {
	env := map[string]string{
		"STAFF_ASSISTANT_ENABLED":         "true",
		"STAFF_ASSISTANT_CONSOLE_ENABLED": "true",
		"STAFF_ASSISTANT_PER_MINUTE":      "2", "STAFF_ASSISTANT_PER_DAY": "3", "STAFF_ASSISTANT_MONTHLY_LIMIT": "10",
		"STAFF_ASSISTANT_AZURE_ENDPOINT": "https://fixture.openai.azure.com",
		"STAFF_ASSISTANT_AZURE_POLICY":   "policy", "STAFF_ASSISTANT_AZURE_API_KEY": "fixture", "STAFF_ASSISTANT_AZURE_DEPLOYMENT": "test",
	}
	get := func(k string) string { return env[k] }
	repo := postgres.New(nil)
	if configuredAssistant(get, repo) == nil {
		t.Fatal("console disabled")
	}
	for k, v := range env {
		delete(env, k)
		if configuredAssistant(get, repo) != nil {
			t.Errorf("missing %s", k)
		}
		env[k] = v
	}
	delete(env, "STAFF_ASSISTANT_CONSOLE_ENABLED")
	env["STAFF_ASSISTANT_REGISTRATION_ENABLED"] = "true"
	if configuredAssistant(get, repo) == nil {
		t.Fatal("registration unexpectedly disabled")
	}
}

func TestPrivateAssistantCannotUseCMSToken(t *testing.T) {
	env := map[string]string{"STAFF_ASSISTANT_ENABLED": "true", "STAFF_ASSISTANT_CONSOLE_ENABLED": "true", "STAFF_ASSISTANT_PER_MINUTE": "2", "STAFF_ASSISTANT_PER_DAY": "3", "STAFF_ASSISTANT_MONTHLY_LIMIT": "10", "HHC_AI_URL": "https://hhc-ai-api.internal", "HHC_AI_CMS_TOKEN": "synthetic-service-identity-for-tests"}
	get := func(k string) string { return env[k] }
	repo := postgres.New(nil)
	if configuredAssistant(get, repo) != nil {
		t.Fatal("CMS token reused")
	}
	env["HHC_AI_ASSISTANT_TOKEN"] = "independent-assistant-service-token-for-tests"
	if configuredAssistant(get, repo) == nil {
		t.Fatal("private route disabled")
	}
	delete(env, "HHC_AI_URL")
	delete(env, "HHC_AI_CMS_TOKEN")
	env["HHC_AI_ASSISTANT_URL"] = "https://hhc-ai-api.internal"
	if configuredAssistant(get, repo) == nil {
		t.Fatal("assistant must work during CMS rollback")
	}
}
