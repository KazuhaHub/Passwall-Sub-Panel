package domain

import (
	"errors"
	"testing"
)

func TestNormalizeFamilyAddress(t *testing.T) {
	cases := []struct {
		name    string
		family  string
		in      string
		want    string
		wantErr bool
	}{
		{"empty v4 is unset", FamilyV4, "", "", false},
		{"blank v6 is unset", FamilyV6, "   ", "", false},
		{"v4 literal", FamilyV4, "8.8.8.8", "8.8.8.8", false},
		{"v4 trimmed", FamilyV4, "  8.8.8.8 ", "8.8.8.8", false},
		{"v6 literal canonicalised", FamilyV6, "2001:4860:4860:0:0:0:0:8888", "2001:4860:4860::8888", false},
		{"v6 upper case canonicalised", FamilyV6, "2001:4860:4860::ABCD", "2001:4860:4860::abcd", false},
		{"v6 in the v4 field", FamilyV4, "2001:4860:4860::8888", "", true},
		{"v4 in the v6 field", FamilyV6, "8.8.8.8", "", true},
		{"hostname refused", FamilyV4, "example.com", "", true},
		{"hostname refused v6", FamilyV6, "v6.example.com", "", true},
		{"bracketed v6 refused", FamilyV6, "[2001:4860:4860::8888]", "", true},
		{"zone refused", FamilyV6, "fe80::1%eth0", "", true},
		{"v4-mapped v6 refused", FamilyV6, "::ffff:8.8.8.8", "", true},
		{"private v4 refused", FamilyV4, "10.0.0.1", "", true},
		{"cgnat v4 refused", FamilyV4, "100.64.0.1", "", true},
		{"loopback refused", FamilyV4, "127.0.0.1", "", true},
		{"documentation v4 refused", FamilyV4, "203.0.113.5", "", true},
		{"ula v6 refused", FamilyV6, "fd00::1", "", true},
		{"link-local v6 refused", FamilyV6, "fe80::1", "", true},
		{"documentation v6 refused", FamilyV6, "2001:db8::1", "", true},
		{"unspecified refused", FamilyV4, "0.0.0.0", "", true},
		{"unknown family", "5", "8.8.8.8", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeFamilyAddress(tc.family, tc.in)
			if tc.wantErr {
				if !errors.Is(err, ErrValidation) {
					t.Fatalf("err = %v, want ErrValidation", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got (%q, %v), want %q", got, err, tc.want)
			}
		})
	}
}

func TestAddressFamilyPreferenceNormalizers(t *testing.T) {
	for in, want := range map[string]string{
		"": "", "auto": "auto", "V4": "v4", " v6 ": "v6", "both": "both", "bogus": "",
	} {
		if got := NormalizeUserAddressFamily(in); got != want {
			t.Errorf("NormalizeUserAddressFamily(%q) = %q, want %q", in, got, want)
		}
	}
	// A user's explicit "auto" is a real choice (override a group's "both"
	// back to the original single entry), so it must survive.
	if got := NormalizeUserAddressFamily("auto"); got != AddressFamilyAuto {
		t.Errorf("explicit auto must be kept, got %q", got)
	}
	for in, want := range map[string]string{
		"": "auto", "auto": "auto", "v4": "v4", "v6": "v6", "both": "both", "junk": "auto",
	} {
		if got := NormalizeDefaultAddressFamily(in); got != want {
			t.Errorf("NormalizeDefaultAddressFamily(%q) = %q, want %q", in, got, want)
		}
	}
	if !ValidAddressFamily("both") || ValidAddressFamily("x") || ValidAddressFamily("") {
		t.Error("ValidAddressFamily must accept exactly the four values")
	}
}

func TestResolveAddressFamily(t *testing.T) {
	// user > scoped (group-over-global) setting; a junk stored value falls to auto.
	if got := ResolveAddressFamily("v6", "both"); got != "v6" {
		t.Errorf("user wins: %q", got)
	}
	if got := ResolveAddressFamily("", "both"); got != "both" {
		t.Errorf("setting applies when the user inherits: %q", got)
	}
	if got := ResolveAddressFamily("", ""); got != "auto" {
		t.Errorf("nothing configured is auto: %q", got)
	}
	if got := ResolveAddressFamily("nope", "nope"); got != "auto" {
		t.Errorf("junk is auto: %q", got)
	}
}
