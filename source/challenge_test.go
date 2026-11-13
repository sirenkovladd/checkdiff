package source

import (
	"strings"
	"testing"
)

func TestDetectChallenge(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		want    string
		wantWhy string
	}{
		{
			name:    "cloudflare managed challenge",
			body:    `<!DOCTYPE html><title>Just a moment...</title><script>window._cf_chl_opt={}</script>`,
			want:    "Cloudflare",
			wantWhy: "just a moment...",
		},
		{
			name:    "cloudflare wins over the generic captcha marker",
			body:    `<noscript>Enable JavaScript and cookies to continue</noscript> g-recaptcha cf_chl_opt`,
			want:    "Cloudflare",
			wantWhy: "cf_chl_opt",
		},
		{
			name:    "aws waf",
			body:    `<script src="/challenge.js"></script><input name="aws-waf-token">`,
			want:    "AWS WAF",
			wantWhy: "aws-waf-token",
		},
		{
			name:    "kasada",
			body:    `<script>var k='kpsdk'</script>`,
			want:    "Kasada",
			wantWhy: "kpsdk",
		},
		{
			name:    "akamai",
			body:    "Access Denied\nReference #18.abc",
			want:    "Akamai",
			wantWhy: "reference #",
		},
		{
			name:    "generic captcha",
			body:    `<div class="g-recaptcha"></div>`,
			want:    "captcha",
			wantWhy: "g-recaptcha",
		},
		{
			name: "plain page",
			body: `<html><body>Changelog 2026-11-13</body></html>`,
		},
		{
			name: "empty body",
			body: "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, why := DetectChallenge([]byte(tc.body))
			if tc.want == "" {
				if got != "" {
					t.Fatalf("DetectChallenge = %q, want no challenge", got)
				}
				return
			}
			if !strings.HasPrefix(got, tc.want) {
				t.Errorf("DetectChallenge = %q, want prefix %q", got, tc.want)
			}
			if why != tc.wantWhy {
				t.Errorf("evidence = %q, want %q", why, tc.wantWhy)
			}
		})
	}
}

func TestStatusErrorNamesTheVendor(t *testing.T) {
	body := []byte("<title>Just a moment...</title>")
	err := statusError("https://example.com/x", "403 Forbidden", body)
	msg := err.Error()
	if !strings.Contains(msg, "403 Forbidden") {
		t.Errorf("error = %q, want the status line", msg)
	}
	if !strings.Contains(msg, "Cloudflare") {
		t.Errorf("error = %q, want the vendor named", msg)
	}

	plain := statusError("https://example.com/x", "500 Internal Server Error", []byte("boom")).Error()
	if plain != "GET https://example.com/x: 500 Internal Server Error" {
		t.Errorf("plain error = %q, want the bare status form", plain)
	}
}

func TestNoMatchErrorExplainsAChallengePage(t *testing.T) {
	err := noMatchError(`selector "main"`, []byte("<script>window._cf_chl_opt={}</script>"))
	if !strings.Contains(err.Error(), "Cloudflare") {
		t.Errorf("error = %q, want the vendor named", err)
	}
	if !strings.Contains(err.Error(), "challenge page") {
		t.Errorf("error = %q, want it to call out the challenge page", err)
	}

	err = noMatchError(`selector "main"`, []byte("<html><body>nothing here</body></html>"))
	if !strings.Contains(err.Error(), `selector "main"`) {
		t.Errorf("error = %q, want the selector named", err)
	}
	if strings.Contains(err.Error(), "challenge") {
		t.Errorf("error = %q, want no challenge claim on a plain page", err)
	}
}
