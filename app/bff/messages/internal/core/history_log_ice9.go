package core

import (
	"fmt"

	"github.com/teamgram/proto/mtproto"
)

// historyLine is one log line for messages.getHistory: what was asked and
// which messages went back (#305). On 28 Nov one iPhone asked getHistory and
// getPeerDialogs 1567 times in 43 seconds, each answered at once without an
// error, and the log held only the method names - nothing said which chat,
// which offset, or whether the answer held the message the dialog pointed at.
func (c *MessagesCore) loggedHistory(in *mtproto.TLMessagesGetHistory, peer *mtproto.PeerUtil, out *mtproto.Messages_Messages) *mtproto.Messages_Messages {
	c.Logger.Infof("%s", historyLine(in, peer, out))
	return out
}

func historyLine(in *mtproto.TLMessagesGetHistory, peer *mtproto.PeerUtil, out *mtproto.Messages_Messages) string {
	return fmt.Sprintf("messages.getHistory - asked: %s offset_id=%d offset_date=%d add_offset=%d limit=%d "+
		"max_id=%d min_id=%d hash=%d; answered: %s",
		peerName(peer), in.GetOffsetId(), in.GetOffsetDate(), in.GetAddOffset(), in.GetLimit(),
		in.GetMaxId(), in.GetMinId(), in.GetHash(), messagesSummary(out))
}

func peerName(peer *mtproto.PeerUtil) string {
	if peer == nil {
		return "none"
	}
	switch peer.PeerType {
	case mtproto.PEER_SELF:
		return fmt.Sprintf("self:%d", peer.PeerId)
	case mtproto.PEER_USER:
		return fmt.Sprintf("user:%d", peer.PeerId)
	case mtproto.PEER_CHAT:
		return fmt.Sprintf("chat:%d", peer.PeerId)
	case mtproto.PEER_CHANNEL:
		return fmt.Sprintf("channel:%d", peer.PeerId)
	}
	return fmt.Sprintf("type%d:%d", peer.PeerType, peer.PeerId)
}

// messagesSummary names the answer's kind, its count and the ids it carries:
// the newest and the oldest, which is what a client compares with the top
// message it holds.
func messagesSummary(out *mtproto.Messages_Messages) string {
	if out == nil {
		return "nothing"
	}
	messages := out.GetMessages()
	if len(messages) == 0 {
		return fmt.Sprintf("%s count=%d, no messages", out.GetPredicateName(), out.GetCount())
	}
	newest, oldest := messages[0].GetId(), messages[0].GetId()
	for _, message := range messages {
		newest = max(newest, message.GetId())
		oldest = min(oldest, message.GetId())
	}
	return fmt.Sprintf("%s count=%d, %d messages, ids %d..%d",
		out.GetPredicateName(), out.GetCount(), len(messages), newest, oldest)
}
