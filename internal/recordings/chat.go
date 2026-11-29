package recordings

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/HallelujahHomeChurch/hhc-web-api/internal/assetclient"
)

type ChatAuthorKind string

const (
	ChatMember   ChatAuthorKind = "member"
	ChatOfficial ChatAuthorKind = "official"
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
	PostChatMessage(context.Context, string, string, ChatAuthorKind, ChatInput, time.Time) (ChatReceipt, bool, error)
}

func (s *Service) PostChatMessage(ctx context.Context, id, user string, kind ChatAuthorKind, input ChatInput) (ChatReceipt, bool, error) {
	input.Text = strings.TrimSpace(input.Text)
	if (kind != ChatMember && kind != ChatOfficial) || !validLiveUUID(id) || !validLiveUUID(user) || !validLiveUUID(input.ClientMessageID) || input.Text == "" || strings.ContainsRune(input.Text, 0) || utf8.RuneCountInString(input.Text) > 200 {
		return ChatReceipt{}, false, ErrInvalid
	}
	repo, ok := s.repo.(chatWriter)
	if !ok {
		return ChatReceipt{}, false, assetclient.ErrUnavailable
	}
	return repo.PostChatMessage(ctx, id, user, kind, input, s.now())
}

type ChatEvent struct {
	AuthorKind  ChatAuthorKind `json:"authorKind"`
	AuthorID    string         `json:"-"`
	DisplayName string         `json:"displayName,omitempty"`
	AvatarURL   string         `json:"avatarUrl,omitempty"`
	Sequence    int64          `json:"-"`
	ID          string         `json:"id"`
	Text        string         `json:"text"`
	CreatedAt   time.Time      `json:"createdAt"`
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

type chatSettingsStore interface {
	ChatEnabled(context.Context, string) (bool, error)
	SetChatEnabled(context.Context, string, string, bool, time.Time) error
}

// An empty room targets the defaults for future broadcasts.
func (s *Service) ChatEnabled(ctx context.Context, room string) (bool, error) {
	if room != "" && !validLiveUUID(room) {
		return false, ErrInvalid
	}
	repo, ok := s.repo.(chatSettingsStore)
	if !ok {
		return false, assetclient.ErrUnavailable
	}
	return repo.ChatEnabled(ctx, room)
}
func (s *Service) SetChatEnabled(ctx context.Context, room, user string, enabled bool) error {
	if (room != "" && !validLiveUUID(room)) || !validLiveUUID(user) {
		return ErrInvalid
	}
	repo, ok := s.repo.(chatSettingsStore)
	if !ok {
		return assetclient.ErrUnavailable
	}
	return repo.SetChatEnabled(ctx, room, user, enabled, s.now())
}
