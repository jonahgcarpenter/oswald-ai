package browser

import "testing"

func TestChallengeMatchTable(t *testing.T) {
	cases := []struct {
		title, text, want string
	}{
		{"Just a moment...", "Enable JavaScript and cookies to continue", "cloudflare_interstitial"},
		{"Prove You're Human", "", "human_verification"},
		{"Oh noes!", "Protected by Anubis", "anubis"},
		{"Client Challenge", "", "cloudflare_interstitial"},
		{"Access Denied", "", "access_denied"},
		{"Example Domain", "This domain is for use in documentation.", ""},
		{"How Cloudflare works", "A normal article about Cloudflare", ""},
	}
	for _, tc := range cases {
		if got := challengeMatch(tc.title, tc.text); got != tc.want {
			t.Errorf("challengeMatch(%q,%q) = %q, want %q", tc.title, tc.text, got, tc.want)
		}
	}
}

func TestSafeNetReason(t *testing.T) {
	if got := safeNetReason("net::ERR_NAME_NOT_RESOLVED"); got != "net::ERR_NAME_NOT_RESOLVED" {
		t.Fatalf("reason = %q", got)
	}
	if got := safeNetReason("page included secret https://example.com/token"); got != "" {
		t.Fatalf("unsafe text leaked: %q", got)
	}
}
