package browser

import (
	"regexp"
	"strings"
)

// challengeMarkersJS reports only explicit challenge-provider DOM markers.
const challengeMarkersJS = `(() => { const out=[]; try { if (document.querySelector('iframe[src*="challenges.cloudflare.com"]')) out.push('turnstile'); if (document.querySelector('#anubis_challenge, [id*="anubis"], script[src*="anubis"]')) out.push('anubis'); if (document.querySelector('#challenge-form, #cf-challenge-running, .cf-browser-verification, [id*="cf-chl"], [class*="cf-challenge"]')) out.push('challenge_dom'); } catch {} return JSON.stringify(out); })()`

var challengePhraseRE = regexp.MustCompile(`(?i)(just a moment\.\.\.|verify you are human|prove you'?re human|are you a robot|client challenge|attention required|checking your browser|enable javascript and cookies to continue|checking if the site connection is secure|access denied|oh noes!|ddos-guard|challenges\.cloudflare\.com)`)

func challengeMatch(title, text string) string {
	combined := title + "\n" + text
	if !challengePhraseRE.MatchString(combined) {
		return ""
	}
	lower := strings.ToLower(combined)
	switch {
	case strings.Contains(lower, "oh noes!"):
		return "anubis"
	case containsAny(lower, "prove you", "verify you are human", "are you a robot", "turnstile", "captcha"):
		return "human_verification"
	case containsAny(lower, "just a moment", "client challenge", "attention required", "checking your browser", "checking if the site connection is secure", "enable javascript and cookies to continue", "ddos-guard"):
		return "cloudflare_interstitial"
	case strings.Contains(lower, "access denied"):
		return "access_denied"
	default:
		return "bot_challenge"
	}
}

func containsAny(s string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}
