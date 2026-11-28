package core

import (
	"testing"

	"github.com/teamgram/proto/mtproto"
)

// The entry of a call the callee took part in wakes nobody; a missed or a busy
// one does, and so does any other message (#304).
func TestACallEntryWakesOnlyForACallNotTaken(t *testing.T) {
	entry := func(reason *mtproto.PhoneCallDiscardReason, seconds int32) *mtproto.Updates {
		return updatesWith(mtproto.MakeTLMessageService(&mtproto.Message{
			Id:     7,
			FromId: mtproto.MakePeerUser(1),
			PeerId: mtproto.MakePeerUser(1),
			Action: mtproto.MakeMessageActionPhoneCall(false, 42, reason, seconds),
		}).To_Message())
	}
	cases := []struct {
		name  string
		ups   *mtproto.Updates
		wakes bool
	}{
		{"talked, hung up", entry(mtproto.MakeTLPhoneCallDiscardReasonHangup(nil).To_PhoneCallDiscardReason(), 42), false},
		{"answered, dropped", entry(mtproto.MakeTLPhoneCallDiscardReasonDisconnect(nil).To_PhoneCallDiscardReason(), 0), false},
		{"declined by the callee", entry(mtproto.MakeTLPhoneCallDiscardReasonHangup(nil).To_PhoneCallDiscardReason(), 0), false},
		{"missed", entry(mtproto.MakeTLPhoneCallDiscardReasonMissed(nil).To_PhoneCallDiscardReason(), 0), true},
		{"busy", entry(mtproto.MakeTLPhoneCallDiscardReasonBusy(nil).To_PhoneCallDiscardReason(), 0), true},
		{"a text", updatesWith(mtproto.MakeTLMessage(&mtproto.Message{
			Id: 8, FromId: mtproto.MakePeerUser(1), PeerId: mtproto.MakePeerUser(1), Message: "hi",
		}).To_Message()), true},
	}
	for _, each := range cases {
		peer, _ := incomingMessagePeer(2, each.ups)
		if (peer != nil) != each.wakes {
			t.Errorf("%s: wakes %v, want %v", each.name, peer != nil, each.wakes)
		}
	}
}

func updatesWith(message *mtproto.Message) *mtproto.Updates {
	return mtproto.MakeTLUpdates(&mtproto.Updates{
		Updates: []*mtproto.Update{mtproto.MakeTLUpdateNewMessage(&mtproto.Update{
			Message_MESSAGE: message, Pts_INT32: 1, PtsCount: 1,
		}).To_Update()},
		Users: []*mtproto.User{}, Chats: []*mtproto.Chat{},
	}).To_Updates()
}
