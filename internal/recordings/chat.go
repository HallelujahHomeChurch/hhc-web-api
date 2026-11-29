package recordings

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
)

var ErrChatClosed = errors.New("live chat is closed")
var ErrChatMuted = errors.New("member is muted in this room")
var ErrChatRate = errors.New("live chat send limit reached")

const ChatSendInterval = 2 * time.Second

type ChatInput struct {
	ClientMessageID string `json:"clientMessageId"`
	Text            string `json:"text"`
}
type ChatReceipt struct {
	ID              string    `json:"id"`
	ClientMessageID string    `json:"clientMessageId"`
	CreatedAt       time.Time `json:"createdAt"`
}
type chatWriter interface {
	PostChatMessage(context.Context, string, string, ChatInput, time.Time) (ChatReceipt, bool, error)
}

func (s *Service) PostChatMessage(ctx context.Context, id, user string, input ChatInput) (ChatReceipt, bool, error) {
	input.Text = strings.TrimSpace(input.Text)
	if !validLiveUUID(id) || !validLiveUUID(user) || !validLiveUUID(input.ClientMessageID) || input.Text == "" || strings.ContainsRune(input.Text, 0) || utf8.RuneCountInString(input.Text) > 200 {
		return ChatReceipt{}, false, ErrInvalid
	}
	repo, ok := s.repo.(chatWriter)
	if !ok {
		return ChatReceipt{}, false, assetclient.ErrUnavailable
	}
	return repo.PostChatMessage(ctx, id, user, input, s.now())
}

type ChatEvent struct {
	AuthorID    string    `json:"-"`
	DisplayName string    `json:"displayName,omitempty"`
	AvatarURL   string    `json:"avatarUrl,omitempty"`
	Sequence    int64     `json:"-"`
	ID          string    `json:"id"`
	Text        string    `json:"text"`
	CreatedAt   time.Time `json:"createdAt"`
}
type chatReader interface {
	ReadChat(context.Context, string, string, int64, bool, time.Time) ([]ChatEvent, error)
	ChatSignals(string) (<-chan struct{}, func())
}

func (s *Service) OpenChat(room, user string) (<-chan struct{}, func(), error) {
	if !validLiveUUID(room) || !validLiveUUID(user) {
		return nil, nil, ErrInvalid
	}
	r, ok := s.repo.(chatReader)
	if !ok {
		return nil, nil, assetclient.ErrUnavailable
	}
	ch, cancel := r.ChatSignals(room)
	return ch, cancel, nil
}
func (s *Service) ReadChat(ctx context.Context, room, user string, after int64, resume bool) ([]ChatEvent, error) {
	r, ok := s.repo.(chatReader)
	if !ok {
		return nil, assetclient.ErrUnavailable
	}
	return r.ReadChat(ctx, room, user, after, resume, s.now())
}
