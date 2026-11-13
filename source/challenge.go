package source

import (
	"fmt"
	"strings"
)

// Challenge signatures. Bot protection is the most common reason a
// candidate source cannot be polled, and the failure is easy to
// misread: a challenge page usually returns 200 (or 403) with a
// handful of kilobytes of JavaScript, so a fetcher that only looks
// for its own selector reports "no matching elements found" and
// sends the user hunting through their config.
//
// DetectChallenge lets a fetcher say what actually happened, and
// cmd/probe reports the same fingerprint up front.

// challengeSignature is one bot-protection vendor's fingerprint.
type challengeSignature struct {
	// Name is the vendor, as reported to the user.
	Name string
	// Markers are body substrings, matched case-insensitively.
	Markers []string
	// Why explains what encountering the vendor means.
	Why string
}

// challengeSignatures is ordered most-specific first: a Cloudflare
// challenge page also contains the word "captcha", so the generic
// entry must come last to avoid shadowing it.
var challengeSignatures = []challengeSignature{
	{Name: "Cloudflare", Markers: []string{"just a moment...", "cf_chl_opt", "cf-chl-", "__cf_chl"}, Why: "managed JS challenge; plain HTTP clients cannot pass it"},
	{Name: "AWS WAF", Markers: []string{"aws-waf-token", "awswafintegration", "challenge.js", "a challenge was not presented"}, Why: "AWS WAF JS challenge"},
	{Name: "Kasada", Markers: []string{"kpsdk", "kasada", "x-kpsdk"}, Why: "Kasada JS challenge"},
	{Name: "DataDome", Markers: []string{"datadome", "captcha-delivery.com"}, Why: "DataDome bot protection"},
	{Name: "PerimeterX", Markers: []string{"_pxcaptcha", "px-captcha", "perimeterx"}, Why: "PerimeterX bot protection"},
	{Name: "Akamai", Markers: []string{"reference #", "akamai bot manager", "_abck"}, Why: "Akamai bot manager"},
	{Name: "Imperva", Markers: []string{"incapsula", "_incap_ses"}, Why: "Imperva/Incapsula bot protection"},
	{Name: "captcha", Markers: []string{"g-recaptcha", "hcaptcha", "recaptcha/api.js"}, Why: "captcha wall"},
}

// DetectChallenge reports which bot-protection vendor served this
// body, the marker that matched, and nothing when the body carries
// no fingerprint. Callers use it to replace a generic
// "no matching elements found" with the real cause.
func DetectChallenge(body []byte) (name, evidence string) {
	if len(body) == 0 {
		return "", ""
	}
	text := strings.ToLower(string(body))
	for _, sig := range challengeSignatures {
		for _, m := range sig.Markers {
			if strings.Contains(text, m) {
				return sig.Name + " (" + sig.Why + ")", m
			}
		}
	}
	return "", ""
}

// statusError builds the error for a non-200 response, naming the
// bot-protection vendor when the body is a challenge page. A bare
// "403 Forbidden" sends the operator looking for a header fix; a
// vendor name tells them the site cannot be polled at all.
func statusError(url, status string, body []byte) error {
	if vendor, _ := DetectChallenge(body); vendor != "" {
		return fmt.Errorf("GET %s: %s (bot protection: %s — not pollable by a plain HTTP client; find another URL for this signal)", url, status, vendor)
	}
	return fmt.Errorf("GET %s: %s", url, status)
}

// noMatchError builds the error for a page that fetched fine but
// yielded no items. When the body is a challenge page the selector
// is not the problem, so say so instead of implying the markup
// changed.
func noMatchError(what string, body []byte) error {
	if vendor, _ := DetectChallenge(body); vendor != "" {
		return fmt.Errorf("no matching elements found: the response is a %s challenge page, not the page content", vendor)
	}
	return fmt.Errorf("no matching elements found for %s", what)
}
