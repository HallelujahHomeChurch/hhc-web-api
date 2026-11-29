package postgres

import (
	"context"
	"github.com/jackc/pgx/v5"
	"sync"
	"time"
)

type chatSignals struct {
	sync.Mutex
	rooms map[string]map[chan struct{}]struct{}
}

func (r *RecordingRepository) ChatSignals(room string) (<-chan struct{}, func()) {
	s := &r.chatSignals
	s.Lock()
	defer s.Unlock()
	if s.rooms == nil {
		s.rooms = make(map[string]map[chan struct{}]struct{})
	}
	if s.rooms[room] == nil {
		s.rooms[room] = make(map[chan struct{}]struct{})
	}
	ch := make(chan struct{}, 1)
	s.rooms[room][ch] = struct{}{}
	return ch, func() {
		s.Lock()
		defer s.Unlock()
		delete(s.rooms[room], ch)
		if len(s.rooms[room]) == 0 {
			delete(s.rooms, room)
		}
	}
}

// Notifications only wake readers. Periodic durable reads also recover gaps
// during startup and listener reconnects.
func (r *RecordingRepository) ListenChat(ctx context.Context, cfg *pgx.ConnConfig) {
	for ctx.Err() == nil {
		conn, err := pgx.ConnectConfig(ctx, cfg)
		if err == nil {
			_, err = conn.Exec(ctx, "LISTEN recording_live_chat")
			for err == nil {
				n, e := conn.WaitForNotification(ctx)
				err = e
				if err != nil {
					break
				}
				s := &r.chatSignals
				s.Lock()
				for ch := range s.rooms[n.Payload] {
					select {
					case ch <- struct{}{}:
					default:
					}
				}
				s.Unlock()
			}
			conn.Close(context.Background())
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}
