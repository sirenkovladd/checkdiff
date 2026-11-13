// Command probe answers the question every checkdiff source type
// eventually forces: "can this URL be fetched at all, and what
// does it return?"
//
// It performs the same plain Go GET a fetcher performs (no
// JavaScript, no browser), reports the status line and body
// size, and fingerprints the bot-protection pages that swallow
// so many candidate sources — Cloudflare, AWS WAF, Kasada,
// DataDome, and friends. When -type is given it then runs the
// real fetcher against the URL, so the extractor, the selector,
// and the coverage of the page's markup are exercised exactly as
// the daemon would exercise them.
//
// Typical uses:
//
//	go run ./cmd/probe https://example.com/page
//	go run ./cmd/probe -type page_llm -selector main https://example.com/campaign
//	go run ./cmd/probe -type html -selector h3 https://example.com/changelog
//	go run ./cmd/probe -json -type json_value -url https://api.example.com/state
//
// A 403 with a challenge fingerprint means the site is not
// pollable and no header tweak will change that; find a URL that
// serves the same signal without the challenge.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"checkdiff/source"
)

// probeUA matches the User-Agent the fetchers send. A probe that
// lied about its identity would answer the wrong question.
const probeUA = "checkdiff/0.1 (+https://github.com)"

// maxBody caps how much of the response is read, matching the
// fetchers' 5 MiB limit.
const maxBody = 5 << 20

func main() {
	var (
		urlFlag      = flag.String("url", "", "URL to probe (also accepted as the first positional argument)")
		typeFlag     = flag.String("type", "", "source type to exercise (page_llm, html, json, json_value, amazon, costco, github_trending, nfvl)")
		selectorFlag = flag.String("selector", "", "selector for html / page_llm")
		promptFlag   = flag.String("prompt", "", "prompt for page_llm")
		cookiesFlag  = flag.String("cookies", "", "Cookie header value (amazon and other session-protected pages)")
		refererFlag  = flag.String("referer", "", "Referer header value")
		jsonFlag     = flag.Bool("json", false, "emit JSON instead of the human-readable report")
		timeoutFlag  = flag.Duration("timeout", 30*time.Second, "per-request timeout")
	)
	flag.Parse()

	target := *urlFlag
	if target == "" && flag.NArg() > 0 {
		target = flag.Arg(0)
	}
	if target == "" {
		fmt.Fprintln(os.Stderr, "usage: probe [flags] <url>")
		flag.PrintDefaults()
		os.Exit(2)
	}

	report := probe(target, probeOptions{
		Type:     *typeFlag,
		Selector: *selectorFlag,
		Prompt:   *promptFlag,
		Cookies:  *cookiesFlag,
		Referer:  *refererFlag,
		Timeout:  *timeoutFlag,
	})

	if *jsonFlag {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fmt.Fprintf(os.Stderr, "encode: %v\n", err)
			os.Exit(1)
		}
	} else {
		fmt.Print(report.Human())
	}

	// Non-zero exit when the URL is not pollable, so the probe
	// composes with shell scripts.
	if report.StatusCode != 200 || report.Challenge != "" || report.FetchError != "" {
		os.Exit(1)
	}
}

// probeOptions is the set of flags that shape a probe.
type probeOptions struct {
	Type     string
	Selector string
	Prompt   string
	Cookies  string
	Referer  string
	Timeout  time.Duration
}

// report is the probe result. It is JSON-serialisable so -json
// can emit it and tests can assert on fields.
type report struct {
	URL          string `json:"url"`
	StatusCode   int    `json:"status_code"`
	Status       string `json:"status"`
	BodyBytes    int    `json:"body_bytes"`
	Challenge    string `json:"challenge,omitempty"`
	ChallengeWhy string `json:"challenge_evidence,omitempty"`
	RequestError string `json:"request_error,omitempty"`

	// Fetcher results, populated only when -type is set.
	FetcherType  string   `json:"fetcher_type,omitempty"`
	Items        int      `json:"items"`
	TextChars    int      `json:"text_chars,omitempty"`
	Preview      string   `json:"preview,omitempty"`
	Titles       []string `json:"titles,omitempty"`
	FetchError   string   `json:"fetch_error,omitempty"`
	BodyTooLarge bool     `json:"body_capped,omitempty"`
}

// probe performs the raw GET and, when opts.Type is set, the real
// fetcher run.
func probe(target string, opts probeOptions) report {
	rep := report{URL: target}

	raw, size, status, err := rawGET(target, opts)
	if err != nil {
		rep.RequestError = err.Error()
	} else {
		rep.StatusCode = status.StatusCode
		rep.Status = status.Status
		rep.BodyBytes = size
		rep.Challenge, rep.ChallengeWhy = detectChallenge(raw)
	}

	if opts.Type == "" {
		return rep
	}

	rep.FetcherType = opts.Type
	src := &source.Source{
		ID:       "probe",
		Name:     "probe",
		Type:     opts.Type,
		URL:      target,
		Selector: opts.Selector,
		Prompt:   opts.Prompt,
		Cookies:  opts.Cookies,
		Referer:  opts.Referer,
	}
	if err := source.Validate(src); err != nil {
		rep.FetchError = "validate: " + err.Error()
		return rep
	}
	items, err := source.Fetch(context.Background(), src, time.Now())
	if err != nil {
		rep.FetchError = err.Error()
		return rep
	}
	rep.Items = len(items)
	for _, it := range items {
		// Tracked text is the signal for text-shaped fetchers
		// (page_llm stores the whole page as the ID); report
		// its length plus a short preview, never the whole
		// thing.
		if len(it.ID) > len(rep.Preview) {
			rep.TextChars = len(it.ID)
			rep.Preview = truncate(it.ID, 200)
		}
		if len(rep.Titles) < 5 {
			rep.Titles = append(rep.Titles, truncate(it.Title, 120))
		}
	}
	if rep.TextChars == 0 {
		rep.TextChars = len(rep.Preview)
	}
	return rep
}

// rawGET performs the plain GET the fetchers perform and returns
// the body, its size, and the response status.
func rawGET(target string, opts probeOptions) ([]byte, int, *http.Response, error) {
	req, err := http.NewRequest("GET", target, nil)
	if err != nil {
		return nil, 0, nil, err
	}
	req.Header.Set("User-Agent", probeUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	if opts.Referer != "" {
		req.Header.Set("Referer", opts.Referer)
	}
	if opts.Cookies != "" {
		req.Header.Set("Cookie", opts.Cookies)
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, 0, resp, err
	}
	return body, len(body), resp, nil
}

// challengeSignature is one bot-protection vendor's fingerprint.
type challengeSignature struct {
	Name string
	// Body markers, matched case-insensitively.
	Markers []string
	// Phrases explaining what the marker means.
	Why string
}

// challengeSignatures is ordered most-specific first: a
// Cloudflare challenge page also contains the word "captcha", so
// the generic entry must come last to avoid shadowing it.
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

// detectChallenge returns the vendor name and the marker that
// matched, or "" when the body carries no challenge fingerprint.
// A short body is itself a hint, but the caller reports size
// separately.
func detectChallenge(body []byte) (name, evidence string) {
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

// Human renders the report for a terminal.
func (r report) Human() string {
	var b strings.Builder
	fmt.Fprintf(&b, "url:       %s\n", r.URL)
	if r.RequestError != "" {
		fmt.Fprintf(&b, "request:   ERROR %s\n", r.RequestError)
	} else {
		fmt.Fprintf(&b, "status:    %s\n", r.Status)
		fmt.Fprintf(&b, "body:      %d bytes\n", r.BodyBytes)
		if r.Challenge != "" {
			fmt.Fprintf(&b, "challenge: %s\n", r.Challenge)
			fmt.Fprintf(&b, "evidence:  %q\n", r.ChallengeWhy)
		} else {
			fmt.Fprintf(&b, "challenge: none detected\n")
		}
	}
	if r.FetcherType != "" {
		label := r.FetcherType
		fmt.Fprintf(&b, "fetcher:   %s\n", label)
		if r.FetchError != "" {
			fmt.Fprintf(&b, "  ERROR: %s\n", r.FetchError)
		} else {
			fmt.Fprintf(&b, "  items: %d (%d chars tracked)\n", r.Items, r.TextChars)
			if r.Preview != "" {
				fmt.Fprintf(&b, "  preview: %q\n", r.Preview)
			}
		}
	}
	if r.RequestError != "" || r.StatusCode != 200 || r.Challenge != "" {
		b.WriteString("verdict:   NOT pollable as-is\n")
	} else if r.FetchError != "" {
		b.WriteString("verdict:   reachable, but the extractor found nothing\n")
	} else if r.FetcherType != "" {
		b.WriteString("verdict:   pollable\n")
	}
	return b.String()
}

// truncate shortens s to max runes, appending an ellipsis when it
// had to cut. Rune-based so a multi-byte page doesn't produce a
// broken preview.
func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
