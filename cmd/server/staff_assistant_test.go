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
