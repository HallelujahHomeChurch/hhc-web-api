package postgres

import (
	"sync"
	"sync/atomic"
	"testing"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/staffassistant"
)

func TestAssistantQuotaAcrossReplicas(t *testing.T) {
	db := openBulletinAuditDB(t)
	reset := func() {
		if _, err := db.Exec("DELETE FROM hhc_web.translation_rate_limit WHERE scope LIKE 'assistant:%'"); err != nil {
			t.Fatal(err)
		}
	}
	reset()
	defer reset()
	var success atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			err := New(db).ReserveAssistant(t.Context(), "staff", 2, 3, 4)
			if err == nil {
				success.Add(1)
			} else if err != staffassistant.ErrLimit {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if success.Load() != 2 {
		t.Fatal("minute limit", success.Load())
	}
	if err := New(db).ReserveAssistant(t.Context(), "staff", 5, 2, 4); err != staffassistant.ErrLimit {
		t.Fatal("day limit", err)
	}
	if err := New(db).ReserveAssistant(t.Context(), "other", 5, 5, 3); err != nil {
		t.Fatal("failed reservations charged")
	}
	if err := New(db).ReserveAssistant(t.Context(), "third", 5, 5, 3); err != staffassistant.ErrLimit {
		t.Fatal("month limit", err)
	}
}
