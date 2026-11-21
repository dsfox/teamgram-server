package core

import "testing"

// The ways a Russian address book writes one number all come out as the
// stored 7961..., and what cannot be read is kept as its digits (#303).
func TestAddressBookNumber(t *testing.T) {
	cases := []struct{ written, region, want string }{
		{"+7 961 123-45-67", "RU", "79611234567"},
		{"8 961 123-45-67", "RU", "79611234567"},
		{"8(961)123-45-67", "RU", "79611234567"},
		{"961 123 45 67", "RU", "79611234567"},
		{"79611234567", "RU", "79611234567"},
		{"+357 99 123456", "RU", "35799123456"},
		{"8 961 123-45-67", "", "89611234567"},
		{"12", "RU", "12"},
	}
	for _, each := range cases {
		if got := addressBookNumber(each.written, each.region); got != each.want {
			t.Errorf("%q in %q: %q, want %q", each.written, each.region, got, each.want)
		}
	}
}

// The importer's country comes off their own number, which every account has;
// the recorded country stands in only when the number cannot be read.
func TestRegionOf(t *testing.T) {
	cases := []struct{ phone, recorded, want string }{
		{"79101234567", "", "RU"},
		{"35799123456", "", "CY"},
		{"79101234567", "CY", "RU"},
		{"12", "RU", "RU"},
		{"", "", ""},
	}
	for _, each := range cases {
		if got := regionOf(each.phone, each.recorded); got != each.want {
			t.Errorf("%q recorded %q: %q, want %q", each.phone, each.recorded, got, each.want)
		}
	}
}
