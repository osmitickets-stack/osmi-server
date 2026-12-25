package services

import "testing"

func TestInstitutionalSupportMeetingRequiresTrustedHTTPSAuthority(t *testing.T) {
	const origin = "https://meeting.example.invalid"
	cases := []struct {
		url     string
		allowed bool
	}{
		{origin + "/private-room", true},
		{"http://meeting.example.invalid/private-room", false},
		{origin + ".example.invalid/private-room", false},
		{"https://meeting.example.invalid@example.invalid/private-room", false},
		{origin + "/private-room?token=private", false},
		{origin + "/private-room#credential", false},
		{origin + "//outside.example.invalid", false},
		{origin + "/", false},
	}
	for _, tt := range cases {
		if got := institutionalMeeting(origin, tt.url); got != tt.allowed {
			t.Errorf("unexpected meeting validation for synthetic case %q: %v", tt.url, got)
		}
	}
	if institutionalMeeting("", origin+"/private-room") {
		t.Fatal("a provider must be configured explicitly")
	}
}

func TestSupportAttestationRequiresIndependentEvidence(t *testing.T) {
	cases := []struct {
		categories []string
		allowed    bool
	}{
		{[]string{"institutional_record", "masked_payment_record"}, true},
		{[]string{"authorization_record", "institutional_record"}, true},
		{[]string{"masked_payment_record"}, false},
		{[]string{"institutional_record", "institutional_record"}, false},
		{[]string{"authorization_record", "masked_payment_record"}, false},
		{[]string{"institutional_record", "arbitrary_note"}, false},
	}
	for _, tt := range cases {
		if got := supportEvidenceSufficient(tt.categories); got != tt.allowed {
			t.Errorf("unexpected category decision %v", tt.categories)
		}
	}
}
