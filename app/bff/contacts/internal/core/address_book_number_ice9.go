package core

import (
	"github.com/nyaruka/phonenumbers"

	userpb "github.com/teamgram/teamgram-server/app/service/biz/user/user"
)

// addressBookNumber reads a number from somebody's address book the way their
// own phone would dial it (#303).
//
// The database keeps a number as its international digits, 7961... for a
// Russian one. An address book keeps it as a person typed it: "8 961 ...",
// the way a Russian number is written at home, or "961 ..." with no country
// at all. Keeping only the digits made those 8961... and 961..., which match
// nobody, so Elena's book held Olga and the import never found her.
//
// Read in the importer's country, the number comes out as the one dialled. A
// number that does not read as a valid one is kept as digits only, which is
// all the import did before, so nothing that used to be found is lost.
func addressBookNumber(phone, region string) string {
	digits := normalizePhone(phone)
	if region == "" {
		return digits
	}
	parsed, err := phonenumbers.Parse(phone, region)
	if err != nil || !phonenumbers.IsValidNumber(parsed) {
		return digits
	}
	return normalizePhone(phonenumbers.Format(parsed, phonenumbers.E164))
}

// importerRegion is the country of the importer's own number, the one their
// phone dials in. Read off the number rather than users.country_code: more
// than half the accounts have that column empty, and every account has a
// number. Empty when neither can be read, and then numbers are taken as
// written.
func (c *ContactsCore) importerRegion() string {
	user, err := c.svcCtx.Dao.UserClient.UserGetImmutableUser(c.ctx, &userpb.TLUserGetImmutableUser{
		Id: c.MD.UserId,
	})
	if err != nil || user == nil || user.GetUser() == nil {
		c.Logger.Errorf("contacts.importContacts - no country for %d, numbers taken as written: %v", c.MD.UserId, err)
		return ""
	}
	return regionOf(user.GetUser().GetPhone(), user.GetUser().GetCountryCode())
}

// regionOf is the country a stored number (international digits) belongs to,
// or the recorded one when the number does not read as valid.
func regionOf(phone, recorded string) string {
	if parsed, err := phonenumbers.Parse("+"+normalizePhone(phone), ""); err == nil && phonenumbers.IsValidNumber(parsed) {
		if region := phonenumbers.GetRegionCodeForNumber(parsed); region != "" && region != "ZZ" {
			return region
		}
	}
	return recorded
}
