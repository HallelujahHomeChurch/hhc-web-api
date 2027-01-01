package publication

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func TestTraditionalBulletinNotificationRetryReplaysFrozenCommand(t *testing.T) {
	payload := NotificationSubmissionPayload{
		Name: "合成週報", ActorID: "synthetic-actor", RequestID: "synthetic-request", IdempotencyKey: "notification:v2:bulletin:synthetic-issue:general:g0",
		Source: &BulletinSource{Kind: "bulletin", IssueID: "synthetic-issue", Series: "general", NotificationGeneration: 0},
		Notifications: []NotificationCommand{{
			Channel: "email", AudienceType: "bulletin_members",
			Translations:         map[string]NotificationTranslation{"zh-Hant": {Subject: "合成週報已發布", Body: "合成內容", ClickBehavior: "url", ActionURL: "/zh-Hant/literature-ministry"}},
			RequiredEntitlements: map[string]string{"zh-Hant": "bulletin.general.zh-Hant.access"},
		}},
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	repo := &workerRepository{event: Event{ID: "synthetic-event", EventType: "bulletin.notification.submit", AggregateID: "synthetic-issue", Attempts: 1, Payload: data}}
	provider := &workerNotifications{err: errors.New("synthetic response lost")}
	worker := NewWorker(repo, &workerAssets{}, 5, provider)
	if processed, err := worker.processNext(t.Context()); err != nil || !processed || repo.retryCount != 1 || repo.completeCount != 0 || repo.failCount != 0 {
		t.Fatal("transient failure lost the pending command", processed, err, repo.retryCount, repo.completeCount, repo.failCount)
	}
	first := provider.submission
	provider.err = nil
	repo.claimed = false
	repo.event.Attempts = 2
	if processed, err := worker.processNext(t.Context()); err != nil || !processed || repo.completeCount != 1 || !reflect.DeepEqual(first, provider.submission) || first.IdempotencyKey != payload.IdempotencyKey {
		t.Fatal("retry changed the frozen notification command", processed, err)
	}
}
