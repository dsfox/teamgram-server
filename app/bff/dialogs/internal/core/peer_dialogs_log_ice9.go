package core

import (
	"fmt"
	"strings"

	"github.com/teamgram/proto/mtproto"
)

// peerDialogsLine is one log line for messages.getPeerDialogs: which dialogs
// were asked and what each answered dialog says (#305). The 28 Nov loop
// alternated this with getHistory 1567 times and the log named only the
// methods; a dialog whose top message the history does not return is the
// kind of answer a client asks about again.
func (c *DialogsCore) loggedPeerDialogs(in *mtproto.TLMessagesGetPeerDialogs, out *mtproto.Messages_PeerDialogs) *mtproto.Messages_PeerDialogs {
	c.Logger.Infof("%s", peerDialogsLine(in, out))
	return out
}

func peerDialogsLine(in *mtproto.TLMessagesGetPeerDialogs, out *mtproto.Messages_PeerDialogs) string {
	asked := make([]string, 0, len(in.GetPeers()))
	for _, peer := range in.GetPeers() {
		if peer.GetPredicateName() == mtproto.Predicate_inputDialogPeerFolder {
			asked = append(asked, fmt.Sprintf("folder:%d", peer.GetFolderId()))
			continue
		}
		asked = append(asked, inputPeerName(peer.GetPeer()))
	}
	answered := make([]string, 0, len(out.GetDialogs()))
	for _, dialog := range out.GetDialogs() {
		answered = append(answered, fmt.Sprintf("%s top=%d in=%d out=%d unread=%d",
			dialogPeerName(dialog.GetPeer()), dialog.GetTopMessage(), dialog.GetReadInboxMaxId(),
			dialog.GetReadOutboxMaxId(), dialog.GetUnreadCount()))
	}
	ids := make([]string, 0, len(out.GetMessages()))
	for _, message := range out.GetMessages() {
		ids = append(ids, fmt.Sprint(message.GetId()))
	}
	return fmt.Sprintf("messages.getPeerDialogs - asked: [%s]; answered: [%s], messages [%s]",
		strings.Join(asked, ", "), strings.Join(answered, "; "), strings.Join(ids, " "))
}

func inputPeerName(peer *mtproto.InputPeer) string {
	switch peer.GetPredicateName() {
	case mtproto.Predicate_inputPeerSelf:
		return "self"
	case mtproto.Predicate_inputPeerUser:
		return fmt.Sprintf("user:%d", peer.GetUserId())
	case mtproto.Predicate_inputPeerChat:
		return fmt.Sprintf("chat:%d", peer.GetChatId())
	case mtproto.Predicate_inputPeerChannel:
		return fmt.Sprintf("channel:%d", peer.GetChannelId())
	}
	return peer.GetPredicateName()
}

func dialogPeerName(peer *mtproto.Peer) string {
	switch peer.GetPredicateName() {
	case mtproto.Predicate_peerUser:
		return fmt.Sprintf("user:%d", peer.GetUserId())
	case mtproto.Predicate_peerChat:
		return fmt.Sprintf("chat:%d", peer.GetChatId())
	case mtproto.Predicate_peerChannel:
		return fmt.Sprintf("channel:%d", peer.GetChannelId())
	}
	return peer.GetPredicateName()
}
