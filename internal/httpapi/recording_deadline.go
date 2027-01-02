package httpapi

import (
	"context"
	"net/http"
	"time"
)

// Start before entitlement checks so authorization, pool waits, transactions
// and Asset calls share one budget. Streaming and ingest have separate lifetimes.
func recordingOperationDeadline(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		next(w, r.WithContext(ctx))
	}
}
