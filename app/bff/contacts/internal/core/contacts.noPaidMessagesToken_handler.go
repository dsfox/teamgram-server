package core

import (
	"github.com/teamgram/proto/mtproto"
)

// ContactsExportNoPaidMessagesToken
// contacts.exportNoPaidMessagesToken#83c586ae flags:# revoke:flags.0?true temporary:flags.1?true = ExportedNoPaidMessagesToken;
//
// Layer 232. The token lets somebody write without paying; ice9 has no paid messages.
func (c *ContactsCore) ContactsExportNoPaidMessagesToken(in *mtproto.TLContactsExportNoPaidMessagesToken) (*mtproto.ExportedNoPaidMessagesToken, error) {
	c.Logger.Errorf("contacts.exportNoPaidMessagesToken: not implemented, ice9 has no paid messages")

	return nil, mtproto.ErrMethodNotImpl
}

// ContactsImportNoPaidMessagesToken
// contacts.importNoPaidMessagesToken#35a7c6ca user_id:InputUser token:string = User;
//
// Layer 232. See ContactsExportNoPaidMessagesToken.
func (c *ContactsCore) ContactsImportNoPaidMessagesToken(in *mtproto.TLContactsImportNoPaidMessagesToken) (*mtproto.User, error) {
	c.Logger.Errorf("contacts.importNoPaidMessagesToken: not implemented, ice9 has no paid messages")

	return nil, mtproto.ErrMethodNotImpl
}
