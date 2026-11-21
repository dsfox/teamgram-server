// Copyright (c) 2021-present,  Teamgram Studio (https://teamgram.io).
//  All rights reserved.
//
// Author: teamgramio (teamgram.io@gmail.com)
//

package core

import (
	"strings"

	"github.com/teamgram/proto/mtproto"
	userpb "github.com/teamgram/teamgram-server/app/service/biz/user/user"
)

// ice9: normalizePhone keeps only the digits, the shape the database stores
func normalizePhone(phone string) string {
	var digits strings.Builder
	for _, r := range phone {
		if r >= '0' && r <= '9' {
			digits.WriteRune(r)
		}
	}
	return digits.String()
}

// ContactsImportContacts
// contacts.importContacts#2c800be5 contacts:Vector<InputContact> = contacts.ImportedContacts;
// ice9: adds whoever of the address book is registered as a contact and returns them
func (c *ContactsCore) ContactsImportContacts(in *mtproto.TLContactsImportContacts) (*mtproto.Contacts_ImportedContacts, error) {
	var (
		imported = make([]*mtproto.ImportedContact, 0, len(in.GetContacts()))
		retry    = make([]int64, 0)
		found    = make([]int64, 0, len(in.GetContacts()))
		names    = make(map[int64]*mtproto.InputContact, len(in.GetContacts()))
	)

	region := c.importerRegion() // ice9: a number is read the way the importer's phone dials it (#303)
	for _, contact := range in.GetContacts() {
		if contact.GetPhone() == "" {
			continue
		}
		phoneContact := contact

		id, err := c.svcCtx.Dao.UserClient.UserGetUserIdByPhone(c.ctx, &userpb.TLUserGetUserIdByPhone{
			Phone: addressBookNumber(phoneContact.GetPhone(), region), // ice9: 8... and 961... find +7 961... (#303)
		})
		if err != nil || id.GetV() == 0 {
			// The number is not registered, which is normal for an address book.
			continue
		}
		if id.GetV() == c.MD.UserId {
			continue // never add yourself to the contacts
		}

		found = append(found, id.GetV())
		names[id.GetV()] = phoneContact
		imported = append(imported, mtproto.MakeTLImportedContact(&mtproto.ImportedContact{
			UserId:   id.GetV(),
			ClientId: phoneContact.GetClientId(),
		}).To_ImportedContact())
	}

	if len(found) == 0 {
		return mtproto.MakeTLContactsImportedContacts(&mtproto.Contacts_ImportedContacts{
			Imported:       imported,
			PopularInvites: []*mtproto.PopularContact{},
			RetryContacts:  retry,
			Users:          []*mtproto.User{},
		}).To_Contacts_ImportedContacts(), nil
	}

	users, err := c.svcCtx.Dao.UserClient.UserGetMutableUsersV2(c.ctx, &userpb.TLUserGetMutableUsersV2{
		Id:      append([]int64{c.MD.UserId}, found...),
		Privacy: true,
		HasTo:   true,
		To:      found,
	})
	if err != nil {
		c.Logger.Errorf("contacts.importContacts - error: %v", err)
		return nil, err
	}

	for _, id := range found {
		contact := names[id]
		if _, err = c.svcCtx.Dao.UserClient.UserAddContact(c.ctx, &userpb.TLUserAddContact{
			UserId:                   c.MD.UserId,
			AddPhonePrivacyException: mtproto.BoolFalse,
			Id:                       id,
			FirstName:                contact.GetFirstName(),
			LastName:                 contact.GetLastName(),
			Phone:                    addressBookNumber(contact.GetPhone(), region), // ice9: kept as found (#303)
		}); err != nil {
			// ice9: a failed contact goes to retry_contacts, the import goes on
			c.Logger.Errorf("contacts.importContacts - adding %d: %v", id, err)
			retry = append(retry, contact.GetClientId())
		}
	}

	return mtproto.MakeTLContactsImportedContacts(&mtproto.Contacts_ImportedContacts{
		Imported:       imported,
		PopularInvites: []*mtproto.PopularContact{},
		RetryContacts:  retry,
		Users:          users.GetUserListByIdList(c.MD.UserId, found...),
	}).To_Contacts_ImportedContacts(), nil
}
