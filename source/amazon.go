package source

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"time"

	"checkdiff/template"
	"golang.org/x/net/html"
)

// amazonFetcher implements the Fetcher interface for the
// "amazon" source type, which covers two Amazon page shapes:
//
//  1. Shipment tracking pages (e.g.
//     https://www.amazon.ca/gp/your-account/ship-track?itemId=...
//     &orderId=...&shipmentId=...). The page contains a div with
//     role="list" and class "pt-status-milestones" whose
//     aria-label and the data-last-reached child describe the
//     current delivery state ("Out for delivery; Step 3 of 4
//     (51%)"). When the state changes between runs, the user is
//     notified.
//  2. Product pages (e.g. https://www.amazon.ca/dp/B0D5M6NB2Z).
//     The fetcher extracts the buy-box availability text from the
//     div with id "availability" (e.g. "Only 8 left in stock.")
//     and the product title for context. When the availability
//     text changes between runs, the user is notified.
//
// Fetch auto-detects the shape: if the milestones div is
// present the tracking parser runs, otherwise the product
// parser runs. If Amazon redesigns either page, the
// corresponding parser will need an update.
//
// Where the json_value fetcher is the right choice: a JSON
// field that exposes the current state as a single string.
//
// Where amazon is the right choice: an Amazon HTML page where
// the current state is buried inside a specific DOM structure.
// The fetcher hard-codes the selectors it knows about
// (pt-status-milestones, data-last-reached, availability, etc.); if Amazon
// redesigns the page, the fetcher will need an update.
//
// Diff semantics: a single Item whose ID is the formatted
// status string (tracking) or the availability text (product). When the ID changes, the diff machinery in
// check.One produces one added Item and one removed Item,
// and the Format helper renders a "from X to Y"
// notification.
//
// Cookies: Amazon's tracking page requires the user's
// session cookies to be sent, otherwise the response is a
// redirect to sign-in (or a bot-detection challenge). Product
// pages are visible anonymously, so cookies are optional there.
// The user provides the Cookie header value via the optional
// `cookies` field in the source config. Keep the config
// file's permissions restrictive — the daemon writes it
// 0600 — since session cookies are a long-lived credential.
type amazonFetcher struct{}

// Type returns the registry key for this fetcher.
func (amazonFetcher) Type() string { return "amazon" }

// amazonStatus is the parsed state of an Amazon tracking
// page. The Value() method returns the canonical string
// used as the Item's ID; any change in Value() between
// runs triggers a notification.
type amazonStatus struct {
	// AriaLabel is the full aria-label of the milestones
	// div, e.g. "Delivery status: Out for delivery; Step 3
	// of 4.".
	AriaLabel string
	// CurrentStep is the text of the milestone marked
	// data-last-reached="true" (e.g. "Out for delivery").
	CurrentStep string
	// StepCount is the "Step X of Y" portion of the
	// aria-label (e.g. "Step 3 of 4").
	StepCount string
	// Percent is the in-progress percent (e.g. "51"). This
	// is the data-percent-complete of the NEXT milestone
	// (the one not yet reached) when one exists, or the
	// current milestone's own percent (always 100) when the
	// package is fully delivered. Stored as a string so the
	// caller's percent value (e.g. "51", "100", or "0") can
	// be formatted without lossy float conversion.
	Percent string
}

// Value returns the canonical status string used as the
// Item's ID. Format: "{CurrentStep}; {StepCount} ({Percent}%)"
// — matching the user's example "Out for delivery; Step 3
// of 4 (51%)". When StepCount is empty (the aria-label has
// no "Step X of Y" segment), the step part is dropped:
// "Out for delivery (51%)". When Percent is also empty
// (e.g. the percent couldn't be determined), the trailing
// parens are dropped: "Out for delivery".
func (s amazonStatus) Value() string {
	var b strings.Builder
	b.WriteString(s.CurrentStep)
	if s.StepCount != "" {
		b.WriteString("; ")
		b.WriteString(s.StepCount)
	}
	if s.Percent != "" {
		fmt.Fprintf(&b, " (%s%%)", s.Percent)
	}
	return b.String()
}

// Fetch retrieves the current Amazon state. Tracking pages
// return the formatted delivery status; product pages return
// the buy-box availability text. The page is fetched with
// realistic browser headers (User-Agent, Accept, etc.) and
// the user's session cookies (if provided). Returns a single
// Item whose ID is the formatted status string (tracking) or
// the availability text (product); a change in the ID between
// runs triggers a notification.
func (amazonFetcher) Fetch(ctx context.Context, s *Source, now time.Time) ([]Item, error) {
	url := template.Render(s.URL, now)
	if fetchVerbose {
		log.Printf("[%s] fetch: GET %s", s.ID, url)
	}

	// A cookie jar keeps whatever Amazon sets across the
	// interstitial handshake below, the way a browser would.
	// The user's session cookies (if configured) still travel
	// in the request header.
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Timeout: 30 * time.Second, Jar: jar}

	body, code, err := amazonGet(ctx, client, s, url)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %d %s", url, code, http.StatusText(code))
	}

	// Amazon answers a client it suspects with a small
	// "Continue shopping" interstitial instead of the page.
	// It is not a captcha: submitting the form it carries
	// clears the flag server-side, after which the real page
	// is served. Without that handshake every poll from a
	// throttled IP fails with "availability not found".
	if clearURL := amazonInterstitialURL(url, body); clearURL != "" {
		log.Printf("[%s] amazon interstitial (bot check), clearing", s.ID)
		if cleared, cerr := amazonClearInterstitial(ctx, client, clearURL); cerr != nil {
			log.Printf("[%s] clearing amazon interstitial failed: %v", s.ID, cerr)
		} else if cleared {
			if b2, st2, gerr := amazonGet(ctx, client, s, url); gerr == nil && st2 == http.StatusOK {
				body = b2
			}
		}
	}

	status, err := parseAmazonStatus(body)
	if err == nil {
		if fetchVerbose {
			log.Printf("[%s] fetch ok: status=%q (percent=%q)", s.ID, status.Value(), status.Percent)
		}
		return []Item{{
			ID:    status.Value(),
			Title: status.Value(),
			Body:  status.AriaLabel,
		}}, nil
	}
	// Not a tracking page (or the tracking div is missing):
	// fall through to the product parser unless the tracking
	// parse failed for a different, specific reason (e.g. the
	// div exists but no milestone is marked last-reached).
	// Masking those errors behind a product-parse error would
	// hide the real problem. Both error paths report the body
	// size: a few KB means a captcha/sign-in page, ~MBs means
	// Amazon changed the markup — that distinction is what
	// decides the fix.
	if !strings.Contains(err.Error(), "delivery status div not found") {
		return nil, fmt.Errorf("%w (body %d bytes)", err, len(body))
	}

	availability, title, err := parseAmazonProduct(body)
	if err != nil {
		return nil, fmt.Errorf("%w (body %d bytes)", err, len(body))
	}
	if fetchVerbose {
		log.Printf("[%s] fetch ok: availability=%q (product=%q)", s.ID, availability, title)
	}
	return []Item{{
		ID:    availability,
		Title: availability,
		Body:  title,
	}}, nil
}

// Validate applies the amazon-specific defaults: URL is
// required. Cookies is optional but the tracking page
// requires session cookies for most users; without them
// the response is usually a sign-in redirect and the
// fetcher returns an error (no status div found). Product
// pages are visible anonymously, so cookies are optional
// there.
func (amazonFetcher) Validate(s *Source) error {
	if s.URL == "" {
		return fmt.Errorf("amazon requires url")
	}
	return nil
}

// Format builds a "status changed" notification. The diff
// for an amazon source is one removed (old status/availability)
// + one added (new status/availability), and the format helper
// surfaces both so the user can see exactly what changed. The
// Click header points at the source's URL so tapping the
// notification opens the tracked page (tracking or product).
func (amazonFetcher) Format(ctx context.Context, s *Source, added, removed []Item) Notification {
	var oldVal, newVal string
	if len(removed) > 0 {
		oldVal = removed[0].Title
	}
	if len(added) > 0 {
		newVal = added[0].Title
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Status changed for %s\n\n", s.Name)
	if oldVal != "" {
		fmt.Fprintf(&b, "From: %s\n", oldVal)
	}
	if newVal != "" {
		fmt.Fprintf(&b, "To:   %s\n", newVal)
	}
	if !s.HideSource {
		fmt.Fprintf(&b, "\nSource: %s\n", s.URL)
	}

	return Notification{
		Title:    fmt.Sprintf("📦 %s: %s", s.Name, newVal),
		Body:     b.String(),
		Priority: "default",
		Tags:     "package",
		Click:    s.URL,
	}
}

// isAmazonTrackingURL reports whether rawURL looks like an
// Amazon shipment tracking page (the gp/your-account/ship-track
// shape). The default order-history Referer is only derived for
// these URLs; product pages (dp, gp/product, gp/aw/d, ...) must
// not carry it — Amazon answers those with a captcha when the
// Referer claims the navigation came from the order history.
func isAmazonTrackingURL(rawURL string) bool {
	return strings.Contains(rawURL, "ship-track")
}

// defaultAmazonReferer returns a sensible default Referer
// for the supplied Amazon tracking URL: the order history
// page on the same host, which is the natural navigation
// path a real user takes to reach a tracking page. The URL
// is one of amazon.com / amazon.ca / amazon.de / etc.; the
// order history path is the same on all of them
// (/gp/css/order-history/). Returns "" if the URL can't be
// parsed (e.g. it doesn't have a "://" or a host).
func defaultAmazonReferer(rawURL string) string {
	i := strings.Index(rawURL, "://")
	if i < 0 {
		return ""
	}
	rest := rawURL[i+3:]
	j := strings.IndexAny(rest, "/?#")
	if j < 0 {
		return rawURL + "/gp/css/order-history/"
	}
	// rawURL[:i+3] is "scheme://"; rest[:j] is the host.
	// Concatenated: "scheme://host". Append the standard
	// order history path.
	return rawURL[:i+3+j] + "/gp/css/order-history/"
}

// parseAmazonStatus parses the Amazon tracking page HTML
// and returns the current delivery status. Returns an
// error if the status div isn't present (e.g. the user
// was redirected to a sign-in page, or Amazon changed the
// HTML). The error message is intentionally
// user-actionable: it tells the user the page may have
// changed, so they can update the fetcher if Amazon
// redesigned the tracking page.
func parseAmazonStatus(body []byte) (amazonStatus, error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return amazonStatus{}, fmt.Errorf("parse HTML: %w", err)
	}

	root := findMilestonesDiv(doc)
	if root == nil {
		return amazonStatus{}, errors.New("delivery status div not found (page may require sign-in, or the HTML has changed)")
	}

	ariaLabel := getAttr(root, "aria-label")
	if ariaLabel == "" {
		return amazonStatus{}, errors.New("delivery status div has no aria-label")
	}

	// Walk the milestone children in order. The current
	// step is the one with data-last-reached="true". The
	// percent is the data-percent-complete of the NEXT
	// milestone (the one currently in progress, e.g.
	// "Delivered" while "Out for delivery" is the current
	// step). If no next milestone exists, the package is
	// fully delivered and we use the current step's own
	// percent (which is 100).
	var currentStep string
	var currentPercent string
	var nextPercent string
	var sawLastReached bool
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && hasClass(n, "pt-status-milestone") {
			lastReached := getAttr(n, "data-last-reached") == "true"
			percent := getAttr(n, "data-percent-complete")
			label := findMilestoneLabel(n)
			if label != "" {
				if lastReached {
					currentStep = label
					currentPercent = percent
					sawLastReached = true
				} else if sawLastReached && nextPercent == "" {
					// First milestone AFTER the
					// last-reached one: its percent is
					// the in-progress value the user
					// sees (e.g. "51" while "Out for
					// delivery" is the current step).
					nextPercent = percent
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)

	if currentStep == "" {
		return amazonStatus{}, errors.New("could not identify current step (no data-last-reached=\"true\" milestone)")
	}

	// If there's no next milestone, the package is fully
	// delivered. The current step's own percent is 100,
	// which is the correct "in-progress" value at that
	// point.
	percent := nextPercent
	if percent == "" {
		percent = currentPercent
	}

	return amazonStatus{
		AriaLabel:   ariaLabel,
		CurrentStep: currentStep,
		StepCount:   extractStepCount(ariaLabel),
		Percent:     percent,
	}, nil
}

// parseAmazonProduct parses an Amazon product page and returns
// the buy-box availability text (e.g. "Only 8 left in stock.")
// plus the product title for context. It targets the div with
// id "availability" — the main offer's stock line — so related
// / sponsored carousel entries (which use different markup and
// mention their own counts) are ignored. Amazon duplicates the
// id on desktop (two divs with the same text); the first
// non-empty match in document order wins. Returns an error when
// no availability text is found (sign-in/captcha page, or Amazon
// changed the markup).
func parseAmazonProduct(body []byte) (availability, title string, err error) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", "", fmt.Errorf("parse HTML: %w", err)
	}

	availability = findAvailabilityText(doc)
	if availability == "" {
		return "", "", errors.New("availability not found (page may require sign-in, show a captcha, or the HTML has changed)")
	}

	title = findProductTitle(doc)
	return availability, title, nil
}

// findAvailabilityText walks the document in order and returns
// the normalized text of the first non-empty div with
// id "availability". Document order matters: the main offer's
// stock line comes before any duplicates, and carousel entries
// don't use this id at all.
func findAvailabilityText(n *html.Node) string {
	var result string
	var walk func(*html.Node) bool
	walk = func(m *html.Node) bool {
		if m.Type == html.ElementNode && m.Data == "div" && getAttr(m, "id") == "availability" {
			if t := strings.TrimSpace(extractText(m)); t != "" {
				result = t
				return true
			}
		}
		for c := m.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	walk(n)
	return result
}

// findProductTitle returns the normalized text of the span with
// id "productTitle", or "" when absent (some layouts omit it;
// availability tracking doesn't depend on it).
func findProductTitle(n *html.Node) string {
	var result string
	var walk func(*html.Node) bool
	walk = func(m *html.Node) bool {
		if m.Type == html.ElementNode && getAttr(m, "id") == "productTitle" {
			if t := strings.TrimSpace(extractText(m)); t != "" {
				result = t
				return true
			}
		}
		for c := m.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	walk(n)
	return result
}

// findMilestonesDiv walks the parsed document depth-first
// and returns the first div with role="list" and class
// containing "pt-status-milestones", or nil if not found.
// The existing htmlSelector type only supports tag + class
// (no attribute matching), so this fetcher walks the DOM
// directly.
func findMilestonesDiv(n *html.Node) *html.Node {
	if n.Type == html.ElementNode && n.Data == "div" {
		if getAttr(n, "role") == "list" && hasClass(n, "pt-status-milestones") {
			return n
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findMilestonesDiv(c); found != nil {
			return found
		}
	}
	return nil
}

// hasClass reports whether n has the given class token in
// its class attribute. Class matching is token-based and
// case-sensitive (matching the htmlSelector helper for the
// html source type).
func hasClass(n *html.Node, class string) bool {
	for _, a := range n.Attr {
		if a.Key == "class" {
			for _, c := range strings.Fields(a.Val) {
				if c == class {
					return true
				}
			}
			return false
		}
	}
	return false
}

// getAttr returns the value of the named attribute on n,
// or "" if the attribute is not present. Case-sensitive
// (HTML attribute names are case-insensitive in practice,
// but the golang.org/x/net/html parser lowercases them
// before calling Data, and Amazon's HTML is well-formed
// enough that callers pass canonical names).
func getAttr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// findMilestoneLabel returns the trimmed text content of
// the element with class "pt-status-milestone-label"
// under n, or "" if not found. Only the first such element
// is considered; the page has one label per milestone.
func findMilestoneLabel(n *html.Node) string {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(m *html.Node) {
		if found != nil {
			return
		}
		if m.Type == html.ElementNode && hasClass(m, "pt-status-milestone-label") {
			found = m
			return
		}
		for c := m.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	if found == nil {
		return ""
	}
	var b strings.Builder
	var collect func(*html.Node)
	collect = func(m *html.Node) {
		if m.Type == html.TextNode {
			b.WriteString(m.Data)
		}
		for c := m.FirstChild; c != nil; c = c.NextSibling {
			collect(c)
		}
	}
	collect(found)
	return strings.TrimSpace(b.String())
}

// extractStepCount parses the "Step X of Y" part from the
// aria-label (e.g. "Delivery status: Out for delivery;
// Step 3 of 4." → "Step 3 of 4"). Returns "" if the
// aria-label doesn't contain a "Step " segment — the
// format helper then drops the step portion from the
// notification value.
func extractStepCount(ariaLabel string) string {
	i := strings.Index(ariaLabel, "Step ")
	if i < 0 {
		return ""
	}
	rest := ariaLabel[i:]
	// The step count ends at the next ';' or '.' or the
	// end of the string.
	for j := 0; j < len(rest); j++ {
		if c := rest[j]; c == ';' || c == '.' {
			return strings.TrimSpace(rest[:j])
		}
	}
	return strings.TrimSpace(rest)
}

// amazonUserAgent is the User-Agent sent on every Amazon request.
// The tracking page is browser-rendered, and the server answers a
// request that doesn't look like a real browser with a sign-in
// redirect (or a bot check).
const amazonUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/150.0.0.0 Safari/537.36"

// amazonGet performs one Amazon request with the browser headers
// the server expects, returning the body and the status code. The
// user's session cookies travel in the Cookie header; the client's
// jar collects whatever Amazon sets in response.
func amazonGet(ctx context.Context, client *http.Client, s *Source, url string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", amazonUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,image/apng,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("Pragma", "no-cache")
	req.Header.Set("DNT", "1")
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Sec-Fetch-User", "?1")
	req.Header.Set("Sec-GPC", "1")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	if s.Cookies != "" {
		req.Header.Set("Cookie", s.Cookies)
	}
	// The Referer is the page the user came from. For tracking
	// pages the default is the order history page (the natural
	// navigation path a real user takes to reach a tracking page);
	// the user can override via the optional `referer` field for
	// regions that use a different landing page. For product pages
	// NO default Referer is sent: probing showed Amazon answers an
	// order-history Referer on a product URL with a captcha page (no
	// availability div), while the same request without a Referer
	// returns the full product page.
	referer := s.Referer
	if referer == "" && isAmazonTrackingURL(url) {
		referer = defaultAmazonReferer(url)
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	// 5 MiB cap, same as the html fetcher. Amazon's tracking page is
	// small (a few hundred KiB) but the shared cap means a
	// misconfigured source can't fill RAM.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return body, resp.StatusCode, nil
}

// amazonInterstitialMarker identifies Amazon's soft bot-check page.
// It is deliberately a page-content match, not a status match: the
// interstitial is served with 200.
const amazonInterstitialMarker = "/errors_page/validateCaptcha"

// amazonInterstitialURL reports whether body is Amazon's
// "Click the button below to continue shopping" interstitial and,
// if so, returns the absolute URL of the clearance form it carries.
//
// The form is a GET with per-response hidden inputs (`amzn`,
// `amzn-r`, `field-keywords`), so the parameters have to be read out
// of this response rather than constructed. Returns "" when the body
// is not the interstitial.
func amazonInterstitialURL(pageURL string, body []byte) string {
	if !bytes.Contains(body, []byte(amazonInterstitialMarker)) {
		return ""
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return ""
	}

	var action string
	params := url.Values{}
	var walk func(*html.Node) bool
	walk = func(n *html.Node) bool {
		if n.Type == html.ElementNode && n.Data == "form" {
			a := getAttr(n, "action")
			if strings.Contains(a, amazonInterstitialMarker) {
				action = a
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					collectInputs(c, params)
				}
				return true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if walk(c) {
				return true
			}
		}
		return false
	}
	walk(doc)
	if action == "" {
		return ""
	}

	base, err := url.Parse(pageURL)
	if err != nil {
		return ""
	}
	ref, err := url.Parse(action)
	if err != nil {
		return ""
	}
	clear := base.ResolveReference(ref)
	clear.RawQuery = params.Encode()
	return clear.String()
}

// collectInputs adds every hidden input under n to params.
func collectInputs(n *html.Node, params url.Values) {
	if n.Type == html.ElementNode && n.Data == "input" {
		name := getAttr(n, "name")
		if name != "" {
			params.Set(name, getAttr(n, "value"))
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		collectInputs(c, params)
	}
}

// amazonClearInterstitial submits the interstitial's clearance
// form and follows the redirect it answers with. Amazon replies 202
// with an empty body; anything below 400 counts as cleared, and the
// caller re-fetches the original page to find out for real.
func amazonClearInterstitial(ctx context.Context, client *http.Client, clearURL string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", clearURL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", amazonUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Upgrade-Insecure-Requests", "1")
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode < 400, nil
}
