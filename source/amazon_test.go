package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// amazonExampleHTML is the structure from the user's example
// (Out for delivery; Step 3 of 4; 51%). The minified form is
// used so the HTML parser sees a single root <html> element
// wrapping the div; the indentation in the user's snippet
// would be fine too, but minified keeps the test data
// compact.
const amazonExampleHTML = `<!doctype html><html><body><div role="list" class="pt-status-milestones" aria-label="Delivery status: Out for delivery; Step 3 of 4.">` +
	`<div role="listitem" class="pt-status-milestone" data-reached="true" data-last-reached="false" data-percent-complete="100">` +
	`<div class="pt-status-milestone-marker"><div class="pt-status-milestone-marker-check"></div></div>` +
	`<div class="pt-status-milestone-label" role="img" aria-label="Ordered: Complete">Ordered</div>` +
	`</div>` +
	`<div role="listitem" class="pt-status-milestone" data-reached="true" data-last-reached="false" data-percent-complete="100">` +
	`<div class="pt-status-milestone-bar"><div class="pt-status-milestone-bar-progress"></div></div>` +
	`<div class="pt-status-milestone-marker"><div class="pt-status-milestone-marker-check"></div></div>` +
	`<div class="pt-status-milestone-label" role="img" aria-label="Shipped: Complete">Shipped</div>` +
	`</div>` +
	`<div role="listitem" class="pt-status-milestone" data-reached="true" data-last-reached="true" data-percent-complete="100">` +
	`<div class="pt-status-milestone-bar"><div class="pt-status-milestone-bar-progress"></div></div>` +
	`<div class="pt-status-milestone-marker"><div class="pt-status-milestone-marker-check"></div></div>` +
	`<div class="pt-status-milestone-label" role="img" aria-label="Out for delivery: Complete">Out for delivery</div>` +
	`</div>` +
	`<div role="listitem" class="pt-status-milestone" data-reached="false" data-last-reached="false" data-percent-complete="51">` +
	`<div class="pt-status-milestone-bar"><div class="pt-status-milestone-bar-progress"></div></div>` +
	`<div class="pt-status-milestone-marker"><div class="pt-status-milestone-marker-check"></div></div>` +
	`<div class="pt-status-milestone-label" role="img" aria-label="Delivered: Incomplete">Delivered</div>` +
	`</div>` +
	`</div></body></html>`

// amazonDeliveredHTML represents the "package is fully
// delivered" state: the last-reached milestone is the LAST
// one in the list, so there's no "next" milestone to read
// the in-progress percent from. The fetcher must fall back
// to the current step's own percent (100) in that case.
const amazonDeliveredHTML = `<!doctype html><html><body><div role="list" class="pt-status-milestones" aria-label="Delivery status: Delivered; Step 4 of 4.">` +
	`<div role="listitem" class="pt-status-milestone" data-reached="true" data-last-reached="false" data-percent-complete="100">` +
	`<div class="pt-status-milestone-label">Ordered</div>` +
	`</div>` +
	`<div role="listitem" class="pt-status-milestone" data-reached="true" data-last-reached="true" data-percent-complete="100">` +
	`<div class="pt-status-milestone-label">Delivered</div>` +
	`</div>` +
	`</div></body></html>`

func TestParseAmazonStatusExample(t *testing.T) {
	// The user's example: Out for delivery, Step 3 of 4, 51%
	// progress (on the next milestone, "Delivered"). The
	// Value() must match the user's example exactly.
	got, err := parseAmazonStatus([]byte(amazonExampleHTML))
	if err != nil {
		t.Fatalf("parseAmazonStatus: %v", err)
	}
	if got.CurrentStep != "Out for delivery" {
		t.Errorf("CurrentStep = %q, want %q", got.CurrentStep, "Out for delivery")
	}
	if got.StepCount != "Step 3 of 4" {
		t.Errorf("StepCount = %q, want %q", got.StepCount, "Step 3 of 4")
	}
	if got.Percent != "51" {
		t.Errorf("Percent = %q, want %q (from the next milestone's data-percent-complete)", got.Percent, "51")
	}
	if got.AriaLabel != "Delivery status: Out for delivery; Step 3 of 4." {
		t.Errorf("AriaLabel = %q", got.AriaLabel)
	}
	if v := got.Value(); v != "Out for delivery; Step 3 of 4 (51%)" {
		t.Errorf("Value = %q, want %q", v, "Out for delivery; Step 3 of 4 (51%)")
	}
}

func TestParseAmazonStatusDelivered(t *testing.T) {
	// When the package is fully delivered, the last-reached
	// milestone is the LAST one in the list. The fetcher
	// must fall back to the current step's own percent
	// (100), not panic or return "".
	got, err := parseAmazonStatus([]byte(amazonDeliveredHTML))
	if err != nil {
		t.Fatalf("parseAmazonStatus: %v", err)
	}
	if got.CurrentStep != "Delivered" {
		t.Errorf("CurrentStep = %q, want %q", got.CurrentStep, "Delivered")
	}
	if got.Percent != "100" {
		t.Errorf("Percent = %q, want %q (current step's own percent)", got.Percent, "100")
	}
	if v := got.Value(); v != "Delivered; Step 4 of 4 (100%)" {
		t.Errorf("Value = %q, want %q", v, "Delivered; Step 4 of 4 (100%)")
	}
}

func TestParseAmazonStatusMissingDiv(t *testing.T) {
	// A sign-in redirect (or a bot-detection challenge) returns
	// HTML without the status div. parseAmazonStatus must
	// surface a clear, user-actionable error rather than
	// panicking or returning a zero value.
	_, err := parseAmazonStatus([]byte(`<!doctype html><html><body>Please sign in</body></html>`))
	if err == nil {
		t.Fatalf("parseAmazonStatus: got nil error, want error")
	}
	if !strings.Contains(err.Error(), "delivery status div not found") {
		t.Errorf("error message should mention 'delivery status div not found', got %q", err.Error())
	}
}

func TestParseAmazonStatusNoLastReached(t *testing.T) {
	// The page is otherwise well-formed but every milestone
	// has data-last-reached="false" (e.g. tracking data is
	// being prepared but not yet finalised). The fetcher
	// must error rather than silently returning an empty
	// current step.
	html := `<div role="list" class="pt-status-milestones" aria-label="Delivery status: ?">` +
		`<div role="listitem" class="pt-status-milestone" data-reached="false" data-last-reached="false" data-percent-complete="0">` +
		`<div class="pt-status-milestone-label">Ordered</div>` +
		`</div></div>`
	_, err := parseAmazonStatus([]byte(html))
	if err == nil {
		t.Fatalf("parseAmazonStatus: got nil error, want error")
	}
	if !strings.Contains(err.Error(), "current step") {
		t.Errorf("error message should mention 'current step', got %q", err.Error())
	}
}

func TestAmazonStatusValueFormat(t *testing.T) {
	// The Value() string is the Item's ID and the
	// notification's title. Every branch of the format
	// helper must produce a coherent string (no stray
	// parens, no missing step).
	cases := []struct {
		name string
		s    amazonStatus
		want string
	}{
		{
			name: "all parts present",
			s:    amazonStatus{CurrentStep: "Out for delivery", StepCount: "Step 3 of 4", Percent: "51"},
			want: "Out for delivery; Step 3 of 4 (51%)",
		},
		{
			name: "no step count",
			s:    amazonStatus{CurrentStep: "Out for delivery", Percent: "51"},
			want: "Out for delivery (51%)",
		},
		{
			name: "no percent",
			s:    amazonStatus{CurrentStep: "Out for delivery", StepCount: "Step 3 of 4"},
			want: "Out for delivery; Step 3 of 4",
		},
		{
			name: "only current step",
			s:    amazonStatus{CurrentStep: "Delivered"},
			want: "Delivered",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.s.Value(); got != c.want {
				t.Errorf("Value() = %q, want %q", got, c.want)
			}
		})
	}
}

func TestExtractStepCount(t *testing.T) {
	cases := []struct {
		name      string
		ariaLabel string
		want      string
	}{
		{
			name:      "full example",
			ariaLabel: "Delivery status: Out for delivery; Step 3 of 4.",
			want:      "Step 3 of 4",
		},
		{
			name:      "delivered",
			ariaLabel: "Delivery status: Delivered; Step 4 of 4.",
			want:      "Step 4 of 4",
		},
		{
			name:      "no step segment",
			ariaLabel: "Delivery status: Delivered.",
			want:      "",
		},
		{
			name:      "no trailing dot",
			ariaLabel: "Delivery status: Shipped; Step 2 of 4",
			want:      "Step 2 of 4",
		},
		{
			name:      "empty aria",
			ariaLabel: "",
			want:      "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := extractStepCount(c.ariaLabel); got != c.want {
				t.Errorf("extractStepCount(%q) = %q, want %q", c.ariaLabel, got, c.want)
			}
		})
	}
}

func TestDefaultAmazonReferer(t *testing.T) {
	// The default Referer is the order history page on the
	// same host as the tracking URL. The order history path
	// is the same on all Amazon regions (/gp/css/order-history/).
	cases := []struct {
		name string
		url  string
		want string
	}{
		{
			name: "amazon.ca tracking URL",
			url:  "https://www.amazon.ca/gp/your-account/ship-track?itemId=jmmplvkqtlmwxsp&orderId=702-3736279-7382631&shipmentId=N4dHz0mQb",
			want: "https://www.amazon.ca/gp/css/order-history/",
		},
		{
			name: "amazon.com tracking URL",
			url:  "https://www.amazon.com/gp/your-account/ship-track?itemId=abc&orderId=123&shipmentId=xyz",
			want: "https://www.amazon.com/gp/css/order-history/",
		},
		{
			name: "no path (just host)",
			url:  "https://www.amazon.de",
			want: "https://www.amazon.de/gp/css/order-history/",
		},
		{
			name: "no scheme",
			url:  "amazon.ca/something",
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := defaultAmazonReferer(c.url); got != c.want {
				t.Errorf("defaultAmazonReferer(%q) = %q, want %q", c.url, got, c.want)
			}
		})
	}
}

func TestAmazonFetcherValidate(t *testing.T) {
	v := amazonFetcher{}
	// url is required.
	if err := v.Validate(&Source{Type: "amazon"}); err == nil {
		t.Errorf("missing url: got nil error, want error")
	}
	// url present is sufficient; cookies/referer are optional.
	if err := v.Validate(&Source{Type: "amazon", URL: "https://www.amazon.ca/gp/your-account/ship-track?itemId=abc"}); err != nil {
		t.Errorf("validate ok case: %v", err)
	}
}

func TestAmazonFetcherFormat(t *testing.T) {
	// The diff for an amazon source is one removed (old
	// status) + one added (new status). The format helper
	// surfaces both and includes the source's URL as the
	// Click target so tapping the notification opens the
	// tracking page.
	s := &Source{
		ID:   "pkg-1",
		Name: "Package 1",
		Type: "amazon",
		URL:  "https://www.amazon.ca/gp/your-account/ship-track?itemId=abc",
	}
	added := []Item{{ID: "Out for delivery; Step 3 of 4 (51%)", Title: "Out for delivery; Step 3 of 4 (51%)"}}
	removed := []Item{{ID: "Shipped; Step 2 of 4 (75%)", Title: "Shipped; Step 2 of 4 (75%)"}}

	n := amazonFetcher{}.Format(context.Background(), s, added, removed)

	if !strings.Contains(n.Title, "Package 1") {
		t.Errorf("Title should name the source, got %q", n.Title)
	}
	if !strings.Contains(n.Title, "Out for delivery") {
		t.Errorf("Title should show the new status, got %q", n.Title)
	}
	if !strings.Contains(n.Body, "From:") || !strings.Contains(n.Body, "Shipped") {
		t.Errorf("Body should show the old status, got:\n%s", n.Body)
	}
	if !strings.Contains(n.Body, "To:") || !strings.Contains(n.Body, "Out for delivery") {
		t.Errorf("Body should show the new status, got:\n%s", n.Body)
	}
	if n.Click != s.URL {
		t.Errorf("Click = %q, want source URL %q", n.Click, s.URL)
	}
	if n.Tags != "package" {
		t.Errorf("Tags = %q, want %q", n.Tags, "package")
	}
}

func TestAmazonFetcherFetchIntegration(t *testing.T) {
	// Drives the full Fetch against a test server serving
	// the example HTML, then asserts the returned Item has
	// the expected ID, Title, and Body. This is the closest
	// we can get to a real end-to-end test without hitting
	// amazon.ca.
	var sawUserAgent string
	var sawCookie string
	var sawReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawUserAgent = r.Header.Get("User-Agent")
		sawCookie = r.Header.Get("Cookie")
		sawReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(amazonExampleHTML))
	}))
	defer srv.Close()

	s := &Source{
		ID:      "pkg-1",
		Name:    "Package 1",
		Type:    "amazon",
		URL:     srv.URL + "/gp/your-account/ship-track?itemId=abc",
		Cookies: "session-id=135-3461069-5839019; ubid-acbca=132-3664403-5444509",
		Referer: "https://www.amazon.ca/gp/css/order-history/",
	}

	items, err := amazonFetcher{}.Fetch(context.Background(), s, time.Now())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("Fetch: got %d items, want 1", len(items))
	}
	want := "Out for delivery; Step 3 of 4 (51%)"
	if items[0].ID != want {
		t.Errorf("Item.ID = %q, want %q", items[0].ID, want)
	}
	if items[0].Title != want {
		t.Errorf("Item.Title = %q, want %q", items[0].Title, want)
	}
	if !strings.Contains(items[0].Body, "Delivery status") {
		t.Errorf("Item.Body should contain the aria-label, got %q", items[0].Body)
	}

	// The fetch must send the cookies and referer through to
	// the server. The User-Agent must look like a real
	// browser, not checkdiff's default "checkdiff/0.1"
	// string, because Amazon serves different content for
	// bot-like UAs.
	if sawUserAgent == "" || !strings.Contains(sawUserAgent, "Mozilla") {
		t.Errorf("User-Agent = %q, want a Mozilla-style browser string", sawUserAgent)
	}
	if sawCookie != s.Cookies {
		t.Errorf("Cookie header = %q, want %q", sawCookie, s.Cookies)
	}
	if sawReferer != s.Referer {
		t.Errorf("Referer header = %q, want %q", sawReferer, s.Referer)
	}
}

func TestAmazonFetcherFetchDefaultReferer(t *testing.T) {
	// When the source's Referer is empty, the fetcher
	// must derive one from the URL's host (the standard
	// /gp/css/order-history/ path on the same host).
	var sawReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawReferer = r.Header.Get("Referer")
		w.Write([]byte(amazonExampleHTML))
	}))
	defer srv.Close()

	s := &Source{
		Type: "amazon",
		URL:  srv.URL + "/gp/your-account/ship-track?itemId=abc",
	}
	items, err := amazonFetcher{}.Fetch(context.Background(), s, time.Now())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	// Just assert that the fetch succeeded and produced
	// exactly one item; the ID was already checked in the
	// main integration test above.
	if len(items) != 1 {
		t.Errorf("Fetch: got %d items, want 1", len(items))
	}
	// httptest.NewServer gives us a 127.0.0.1:port URL;
	// the default referer should be that scheme+host plus
	// the order history path. The exact host:port varies,
	// so check the suffix.
	if !strings.HasSuffix(sawReferer, "/gp/css/order-history/") {
		t.Errorf("default Referer = %q, want suffix /gp/css/order-history/", sawReferer)
	}
}

func TestIsAmazonTrackingURL(t *testing.T) {
	cases := []struct {
		url  string
		want bool
	}{
		{"https://www.amazon.ca/gp/your-account/ship-track?itemId=abc", true},
		{"https://www.amazon.com/gp/your-account/ship-track?x=1", true},
		{"https://www.amazon.ca/dp/B0D5M6NB2Z", false},
		{"https://www.amazon.ca/gp/product/B0D5M6NB2Z", false},
	}
	for _, c := range cases {
		if got := isAmazonTrackingURL(c.url); got != c.want {
			t.Errorf("isAmazonTrackingURL(%q) = %v, want %v", c.url, got, c.want)
		}
	}
}

func TestAmazonFetcherFetchProductSendsNoDefaultReferer(t *testing.T) {
	// Product pages must not carry the default order-history
	// Referer: Amazon answers those with a captcha page when
	// the Referer claims the navigation came from the order
	// history (probed live: Referer → 3.7KB captcha, no
	// Referer → full product page with the availability div).
	var sawReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawReferer = r.Header.Get("Referer")
		w.Write([]byte(amazonProductExampleHTML))
	}))
	defer srv.Close()

	s := &Source{Type: "amazon", URL: srv.URL + "/dp/B0D5M6NB2Z"}
	if _, err := (amazonFetcher{}).Fetch(context.Background(), s, time.Now()); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if sawReferer != "" {
		t.Errorf("product fetch Referer = %q, want empty (no default for product pages)", sawReferer)
	}
}

func TestAmazonFetcherFetchHTTPError(t *testing.T) {
	// A 5xx response from the server must surface as a
	// fetch error (so the user gets a high-priority
	// warning notification, not a silent no-diff).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	s := &Source{Type: "amazon", URL: srv.URL + "/gp/your-account/ship-track?itemId=abc"}
	_, err := amazonFetcher{}.Fetch(context.Background(), s, time.Now())
	if err == nil {
		t.Fatalf("Fetch: got nil error, want error on 5xx")
	}
}

func TestAmazonFetcherFetchSignInRedirect(t *testing.T) {
	// The most common real-world failure: cookies are
	// missing/expired, Amazon returns a sign-in page that
	// has neither the tracking div nor the product
	// availability div. The fetcher must return a clear
	// error, not a zero value (which would silently
	// produce a "no diff" notification and hide the
	// problem).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`<!doctype html><html><body>Please sign in to view this page.</body></html>`))
	}))
	defer srv.Close()

	s := &Source{Type: "amazon", URL: srv.URL + "/gp/your-account/ship-track?itemId=abc"}
	_, err := amazonFetcher{}.Fetch(context.Background(), s, time.Now())
	if err == nil {
		t.Fatalf("Fetch: got nil error, want error when neither status nor availability is present")
	}
	if !strings.Contains(err.Error(), "availability not found") {
		t.Errorf("error should mention missing availability, got %q", err.Error())
	}
	if !strings.Contains(err.Error(), "bytes)") {
		t.Errorf("error should report body size for captcha-vs-markup triage, got %q", err.Error())
	}
}

// amazonProductExampleHTML mirrors the structure of a real
// amazon.ca product page (see B0D5M6NB2Z): the main offer's
// stock line lives in a div with id "availability" (duplicated
// on desktop), while carousel entries mention their own counts
// in unrelated markup that the parser must ignore.
const amazonProductExampleHTML = `<!doctype html><html><body>` +
	`<h1 id="title"><span id="productTitle">Beelink SER8 Mini PC AMD Ryzen 7 8845HS</span></h1>` +
	`<div id="availabilityInsideBuyBox_feature_div">` +
	`<div id="availability"><span class="a-size-base a-color-price primary-availability-message a-text-bold"> Only 8 left in stock. </span></div>` +
	`</div>` +
	`<div id="availability"><span class="a-size-base a-color-price primary-availability-message a-text-bold"> Only 8 left in stock. </span></div>` +
	`<div class="carousel"><div class="_cDE_[sg-redacted]">Only 10 left in stock.</div></div>` +
	`</body></html>`

func TestParseAmazonProductExample(t *testing.T) {
	availability, title, err := parseAmazonProduct([]byte(amazonProductExampleHTML))
	if err != nil {
		t.Fatalf("parseAmazonProduct: %v", err)
	}
	if availability != "Only 8 left in stock." {
		t.Errorf("availability = %q, want %q", availability, "Only 8 left in stock.")
	}
	if title != "Beelink SER8 Mini PC AMD Ryzen 7 8845HS" {
		t.Errorf("title = %q", title)
	}
}

func TestParseAmazonProductVariants(t *testing.T) {
	cases := []struct {
		name string
		html string
		want string
	}{
		{
			name: "in stock",
			html: `<div id="availability"><span>In Stock.</span></div>`,
			want: "In Stock.",
		},
		{
			name: "only N left",
			html: `<div id="availability"> Only 3 left in stock. </div>`,
			want: "Only 3 left in stock.",
		},
		{
			name: "out of stock",
			html: `<div id="availability"><span>Currently unavailable.</span></div>`,
			want: "Currently unavailable.",
		},
		{
			name: "ignores carousel counts",
			html: `<div id="availability"><span>Only 8 left in stock.</span></div><div class="x">Only 10 left in stock.</div>`,
			want: "Only 8 left in stock.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _, err := parseAmazonProduct([]byte(`<!doctype html><html><body>` + c.html + `</body></html>`))
			if err != nil {
				t.Fatalf("parseAmazonProduct: %v", err)
			}
			if got != c.want {
				t.Errorf("availability = %q, want %q", got, c.want)
			}
		})
	}
}

func TestParseAmazonProductMissing(t *testing.T) {
	_, _, err := parseAmazonProduct([]byte(`<!doctype html><html><body>Please sign in</body></html>`))
	if err == nil {
		t.Fatalf("parseAmazonProduct: got nil error, want error")
	}
	if !strings.Contains(err.Error(), "availability not found") {
		t.Errorf("error should mention 'availability not found', got %q", err.Error())
	}
}

func TestAmazonFetcherFetchProductIntegration(t *testing.T) {
	// Drives the full Fetch against a test server serving
	// product HTML: no milestones div, so the product parser
	// must run and return the availability text as the Item.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(amazonProductExampleHTML))
	}))
	defer srv.Close()

	s := &Source{
		ID:   "beelink-ser8",
		Name: "Beelink SER8",
		Type: "amazon",
		URL:  srv.URL + "/dp/B0D5M6NB2Z",
	}

	items, err := amazonFetcher{}.Fetch(context.Background(), s, time.Now())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("Fetch: got %d items, want 1", len(items))
	}
	if items[0].ID != "Only 8 left in stock." {
		t.Errorf("Item.ID = %q, want %q", items[0].ID, "Only 8 left in stock.")
	}
	if items[0].Title != "Only 8 left in stock." {
		t.Errorf("Item.Title = %q, want %q", items[0].Title, "Only 8 left in stock.")
	}
	if !strings.Contains(items[0].Body, "Beelink SER8") {
		t.Errorf("Item.Body should contain the product title, got %q", items[0].Body)
	}
}

func TestAmazonFetcherPrefersTrackingOverProduct(t *testing.T) {
	// A tracking page that also (hypothetically) contains an
	// availability div must still parse as tracking: the
	// milestones div wins when present.
	html := strings.Replace(amazonExampleHTML, "</body>", `<div id="availability"><span>Only 8 left in stock.</span></div></body>`, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(html))
	}))
	defer srv.Close()

	s := &Source{Type: "amazon", URL: srv.URL + "/gp/your-account/ship-track?itemId=abc"}
	items, err := amazonFetcher{}.Fetch(context.Background(), s, time.Now())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("Fetch: got %d items, want 1", len(items))
	}
	want := "Out for delivery; Step 3 of 4 (51%)"
	if items[0].ID != want {
		t.Errorf("Item.ID = %q, want tracking status %q", items[0].ID, want)
	}
}

// amazonInterstitialHTML mirrors the real soft bot-check page
// Amazon serves instead of a product page once an IP is throttled
// (~3.7 KB, HTTP 200, no captcha widget). Submitting its form
// clears the flag server-side.
const amazonInterstitialHTML = `<!DOCTYPE html><html class="a-no-js" lang="en-us"><head><title dir="ltr">Amazon.ca</title></head><body>
<div class="a-container a-padding-double-large">
  <h4>Click the button below to continue shopping</h4>
  <form method="get" action="/errors_page/validateCaptcha" name="">
    <input type="hidden" name="amzn" value="pygB4fVAeByVf2Y8BMUE0Q==" />
    <input type="hidden" name="amzn-r" value="&#047;" />
    <input type="hidden" name="field-keywords" value="NBURPK" />
    <button type="submit" class="a-button-text" alt="Continue shopping">Continue shopping</button>
  </form>
</div>
</body></html>`

func TestAmazonInterstitialURL(t *testing.T) {
	got := amazonInterstitialURL("https://www.amazon.ca/dp/B0D5M6NB2Z", []byte(amazonInterstitialHTML))
	if got == "" {
		t.Fatal("amazonInterstitialURL: got empty, want the clearance URL")
	}
	if !strings.HasPrefix(got, "https://www.amazon.ca/errors_page/validateCaptcha?") {
		t.Errorf("clearance URL = %q, want the absolute validateCaptcha endpoint", got)
	}
	u, err := url.Parse(got)
	if err != nil {
		t.Fatalf("parse %q: %v", got, err)
	}
	want := map[string]string{"amzn": "pygB4fVAeByVf2Y8BMUE0Q==", "amzn-r": "/", "field-keywords": "NBURPK"}
	for k, v := range want {
		if q := u.Query().Get(k); q != v {
			t.Errorf("param %s = %q, want %q", k, q, v)
		}
	}
}

func TestAmazonInterstitialURLIgnoresRealPages(t *testing.T) {
	if got := amazonInterstitialURL("https://www.amazon.ca/dp/B0D5M6NB2Z", []byte(amazonProductExampleHTML)); got != "" {
		t.Errorf("amazonInterstitialURL on a product page = %q, want empty", got)
	}
	if got := amazonInterstitialURL("https://www.amazon.ca/dp/x", []byte(amazonExampleHTML)); got != "" {
		t.Errorf("amazonInterstitialURL on a tracking page = %q, want empty", got)
	}
}

func TestAmazonFetcherClearsInterstitial(t *testing.T) {
	// The first product request gets the bot-check page, the
	// clearance form is submitted, and the retry gets the real
	// page. Before this recovery the fetch failed with
	// "availability not found" on every throttled poll.
	var cleared atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/errors_page/validateCaptcha") {
			if got := r.URL.Query().Get("amzn"); got != "pygB4fVAeByVf2Y8BMUE0Q==" {
				t.Errorf("clearance form amzn = %q, want the token from the interstitial", got)
			}
			cleared.Store(true)
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if !cleared.Load() {
			w.Write([]byte(amazonInterstitialHTML))
			return
		}
		w.Write([]byte(amazonProductExampleHTML))
	}))
	defer srv.Close()

	s := &Source{ID: "beelink-ser8", Name: "Beelink SER8", Type: "amazon", URL: srv.URL + "/dp/B0D5M6NB2Z"}
	items, err := amazonFetcher{}.Fetch(context.Background(), s, time.Now())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 1 || items[0].ID != "Only 8 left in stock." {
		t.Fatalf("items = %+v, want the availability text", items)
	}
	if !cleared.Load() {
		t.Error("the clearance form was never submitted")
	}
}

func TestAmazonFetcherInterstitialSurvivesOneRetry(t *testing.T) {
	// A page that keeps serving the interstitial must still
	// fail, and must fail once — not loop.
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/errors_page/validateCaptcha") {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		hits.Add(1)
		w.Write([]byte(amazonInterstitialHTML))
	}))
	defer srv.Close()

	s := &Source{ID: "x", Type: "amazon", URL: srv.URL + "/dp/B0D5M6NB2Z"}
	if _, err := (amazonFetcher{}).Fetch(context.Background(), s, time.Now()); err == nil {
		t.Fatal("Fetch: got nil error, want the availability error")
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("product requests = %d, want 2 (original + one retry)", got)
	}
}
