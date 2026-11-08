package core

import (
	"github.com/teamgram/proto/mtproto"
)

// MessagesGetShareThemeBackdrops
// messages.getShareThemeBackdrops#f4599ef2 hash:int = ShareThemeBackdrops;
//
// Layer 232. There are no share backdrops; a client asking with its hash holds
// the empty list already, so that is not modified, and anything else is the
// empty list. An answer, not a refusal: the theme sheet asks again on errors.
func (c *AppearanceCore) MessagesGetShareThemeBackdrops(in *mtproto.TLMessagesGetShareThemeBackdrops) (*mtproto.ShareThemeBackdrops, error) {
	if in.GetHash() != 0 {
		return mtproto.MakeTLShareThemeBackdropsNotModified(nil).To_ShareThemeBackdrops(), nil
	}
	return mtproto.MakeTLShareThemeBackdrops(&mtproto.ShareThemeBackdrops{
		Hash:      0,
		Backdrops: []*mtproto.ShareThemeBackdropOption{},
	}).To_ShareThemeBackdrops(), nil
}

// MessagesSetShareTheme
// messages.setShareTheme#698a9b1a peer:InputPeer theme:ShareTheme = Bool;
//
// Layer 232. A share theme is a gift's or a backdrop's, and ice9 has neither.
func (c *AppearanceCore) MessagesSetShareTheme(in *mtproto.TLMessagesSetShareTheme) (*mtproto.Bool, error) {
	c.Logger.Errorf("messages.setShareTheme: not implemented, ice9 has no gifts or share backdrops")

	return nil, mtproto.ErrMethodNotImpl
}
