package core

import (
	"github.com/teamgram/proto/mtproto"
)

// noRecentLocations answers messages.getRecentLocations (#306). Clients ask
// for it when a chat opens, and upstream refused it as an enterprise feature,
// so the client backed off and retried with its service queue behind it.
// Nobody shares a live location here, so the true answer is an empty list.
func noRecentLocations() *mtproto.Messages_Messages {
	return mtproto.MakeTLMessagesMessages(&mtproto.Messages_Messages{
		Messages: []*mtproto.Message{},
		Chats:    []*mtproto.Chat{},
		Users:    []*mtproto.User{},
	}).To_Messages_Messages()
}
