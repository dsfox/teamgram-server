package core

import (
	"strings"
	"testing"

	"github.com/teamgram/proto/mtproto"
)

// The getHistory line names the chat, the offsets and the ids answered (#305).
func TestTheHistoryLineNamesTheChatAndTheIds(t *testing.T) {
	asked := &mtproto.TLMessagesGetHistory{OffsetId: 2131, Limit: 50, Hash: 77}
	peer := &mtproto.PeerUtil{PeerType: mtproto.PEER_USER, PeerId: 136909093}
	message := func(id int32) *mtproto.Message {
		return mtproto.MakeTLMessage(&mtproto.Message{Id: id}).To_Message()
	}
	answered := mtproto.MakeTLMessagesMessages(&mtproto.Messages_Messages{
		Messages: []*mtproto.Message{message(2130), message(2128), message(2129)},
	}).To_Messages_Messages()

	line := historyLine(asked, peer, answered)
	for _, want := range []string{"user:136909093", "offset_id=2131", "limit=50", "hash=77",
		"messages_messages", "3 messages", "ids 2130..2128"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q lacks %q", line, want)
		}
	}

	empty := historyLine(asked, peer, mtproto.MakeTLMessagesMessages(&mtproto.Messages_Messages{}).To_Messages_Messages())
	if !strings.Contains(empty, "no messages") {
		t.Errorf("an empty answer reads %q", empty)
	}
}
