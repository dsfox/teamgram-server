package core

import (
	"github.com/teamgram/proto/mtproto"
)

// What ice9 adds to upstream's mergeUpdatesHelper in merge_updates_helper.go,
// which keeps a one-line call to it (#301).
//
// A phone that sends a message and loses the connection before the answer
// arrives still holds its own copy, keyed by the random_id it sent, and waits.
// When it is back it asks for the difference, which hands it the stored
// message under the server's id and nothing that says it is the one it is
// waiting for. Telegram's server says so with updateMessageID(id, random_id)
// beside the message, and both clients apply it there. Without it the iPhone
// kept its copy as "sending" and, ten minutes on, marked a message that had
// been delivered and answered as not sent: the copy the server returns is MLS
// ciphertext its sender cannot read, so it is hidden and nothing replaced the
// local one.
//
// Only the sender's own copy carries a random_id (the outbox writes it with
// the pts update), so a message somebody else sent never produces one.
func (m *mergeUpdatesHelper) tellSender(update *mtproto.Update) {
	message := update.GetMessage_MESSAGE()
	if update.GetRandomId() == 0 || message == nil || !message.GetOut() {
		return
	}
	m.otherUpdates.PushBack(mtproto.MakeTLUpdateMessageID(&mtproto.Update{
		Id_INT32: message.GetId(),
		RandomId: update.GetRandomId(),
	}).To_Update())
}
