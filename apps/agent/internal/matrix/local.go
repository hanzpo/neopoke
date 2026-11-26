package matrix

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
)

// Local stands in for a homeserver on a cell (NEOPOKE_CHAT=local). The daemon's history
// is already the record of every room, and the owner reaches neo only through the board,
// so rooms are just IDs and sends have nowhere else to go.
type Local struct {
	User string
}

func NewLocal(user string) *Local { return &Local{User: user} }

func localID(prefix string) string {
	b := make([]byte, 9)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b) + ":local"
}

func (l *Local) OnMessage(MessageHandler)                              {}
func (l *Local) OnInvite(InviteHandler)                                {}
func (l *Local) Whoami(context.Context) (string, error)                { return l.User, nil }
func (l *Local) JoinRoom(_ context.Context, id string) (string, error) { return id, nil }
func (l *Local) CreateRoom(context.Context, CreateRoomOptions) (string, error) {
	return localID("!"), nil
}
func (l *Local) SendText(context.Context, string, string) (string, error) { return localID("$"), nil }
func (l *Local) SendMedia(context.Context, string, []byte, MediaOptions) (string, error) {
	return localID("$"), nil
}
func (l *Local) Download(context.Context, string, int64) ([]byte, error) {
	return nil, errors.New("a cell has no media server")
}
func (l *Local) SetTyping(context.Context, string, bool)  {}
func (l *Local) MarkRead(context.Context, string, string) {}
func (l *Local) Stop()                                    {}
func (l *Local) Resume(string)                            {}
func (l *Local) OnSince(func(string))                     {}
func (l *Local) Start(context.Context)                    {}
