package core

import (
	"strings"
	"testing"

	"github.com/teamgram/proto/mtproto"
)

// The getPeerDialogs line names what was asked and each dialog's top and read marks (#305).
func TestThePeerDialogsLineNamesEachDialog(t *testing.T) {
	asked := &mtproto.TLMessagesGetPeerDialogs{Peers: []*mtproto.InputDialogPeer{
		mtproto.MakeTLInputDialogPeer(&mtproto.InputDialogPeer{
			Peer: mtproto.MakeTLInputPeerUser(&mtproto.InputPeer{UserId: 136909093}).To_InputPeer(),
		}).To_InputDialogPeer(),
		mtproto.MakeTLInputDialogPeerFolder(&mtproto.InputDialogPeer{FolderId: 1}).To_InputDialogPeer(),
	}}
	answered := mtproto.MakeTLMessagesPeerDialogs(&mtproto.Messages_PeerDialogs{
		Dialogs: []*mtproto.Dialog{mtproto.MakeTLDialog(&mtproto.Dialog{
			Peer:       mtproto.MakePeerUser(136909093),
			TopMessage: 2131, ReadInboxMaxId: 2130, ReadOutboxMaxId: 2129, UnreadCount: 1,
		}).To_Dialog()},
		Messages: []*mtproto.Message{mtproto.MakeTLMessage(&mtproto.Message{Id: 2131}).To_Message()},
	}).To_Messages_PeerDialogs()

	line := peerDialogsLine(asked, answered)
	for _, want := range []string{"asked: [user:136909093, folder:1]",
		"user:136909093 top=2131 in=2130 out=2129 unread=1", "messages [2131]"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q lacks %q", line, want)
		}
	}
}
