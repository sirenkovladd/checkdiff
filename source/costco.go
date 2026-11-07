package source

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"checkdiff/template"
)

// costcoFetcher implements the Fetcher interface for the
// "costco" source type: a Costco Canada catalog watch. The
// search results page itself is a static JS shell that is
// byte-identical for every keyword (results load client-side
// behind a Kasada challenge), so HTML scraping and the full
// POST search API are both dead ends for a simple poller.
// The typeahead autosuggest endpoint, however, answers plain
// GETs: its suggestions list is empty while the catalog has
// no match and populates once products appear, which is
// exactly the empty→non-empty signal a "notify me when X
// shows up" watch needs.
//
// Diff semantics: one Item per suggestion string (trimmed,
// deduplicated), tracked by its text like the html fetcher.
// An empty suggestion list is the normal "nothing in the
// catalog" state — an empty item list, NOT an error — so the
// first run records a quiet baseline and empty→empty runs
// stay silent. Anything else failing (HTTP error, a response
// without the suggestions key) is an error: loud warning,
// no baseline change.
type costcoFetcher struct{}

// Type returns the registry key for this fetcher.
func (costcoFetcher) Type() string { return "costco" }

// costcoSuggestAPI is the typeahead endpoint. A var (not a
// const) so tests can point it at an httptest server; the
// production value is the gateway the storefront's own
// search page uses.
var costcoSuggestAPI = "https://gdx-api.costco.com/catalog/search/api/v1/search/completeQuery"

// The gateway headers the storefront sends. client-identifier
// is a long-lived public app key embedded in the search
// page's serviceConfigurationGRSSearch block — if 401s
// start, refresh it from there.
const (
	costcoClientIdentifier = "168287ea-1201-45f6-9b45-5bbea49f8ee7"
	costcoClientID         = "CABC" // Costco Canada (USBC = US)
	costcoLocale           = "en-CA"
)

// Fetch returns one Item per typeahead suggestion for the
// source URL's keyword query param.
func (costcoFetcher) Fetch(ctx context.Context, s *Source, now time.Time) ([]Item, error) {
	rendered := template.Render(s.URL, now)
	keyword, err := costcoKeyword(rendered)
	if err != nil {
		return nil, err
	}
	apiURL := costcoSuggestAPI + "?searchTerm=" + url.QueryEscape(keyword) + "&visitorId="
	if fetchVerbose {
		log.Printf("[%s] fetch: GET %s (keyword=%q)", s.ID, apiURL, keyword)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "checkdiff/0.1 (+https://github.com)")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("client-identifier", costcoClientIdentifier)
	req.Header.Set("client_id", costcoClientID)
	req.Header.Set("locale", costcoLocale)
	req.Header.Set("searchResultProvider", "GRS")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GET %s: %s", apiURL, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20)) // suggestions are tiny; cap matches the other fetchers
	if err != nil {
		return nil, err
	}

	suggestions, err := parseCostcoSuggestions(body)
	if err != nil {
		return nil, err
	}

	items := make([]Item, 0, len(suggestions))
	seen := make(map[string]bool, len(suggestions))
	for _, text := range suggestions {
		text = strings.TrimSpace(text)
		if text == "" || seen[text] {
			continue
		}
		seen[text] = true
		items = append(items, Item{ID: text, Title: text})
	}
	if fetchVerbose {
		log.Printf("[%s] fetch ok: %d suggestions (keyword=%q)", s.ID, len(items), keyword)
	}
	return items, nil
}

// Validate requires the search URL with a keyword param to
// watch (e.g. https://www.costco.ca/s?keyword=leatherman).
// The URL doubles as the notification's Click target.
func (costcoFetcher) Validate(s *Source) error {
	if s.URL == "" {
		return fmt.Errorf("costco requires url (a Costco search URL with a keyword param, e.g. https://www.costco.ca/s?keyword=leatherman)")
	}
	if _, err := costcoKeyword(template.Render(s.URL, time.Now())); err != nil {
		return err
	}
	return nil
}

// Format builds an "added/removed" notification for the
// diff with the shared list layout, so newly appearing
// suggestions notify with their terms. Click opens the
// search page (first added item's Link wins when set,
// mirroring the json fetcher).
func (costcoFetcher) Format(ctx context.Context, s *Source, added, removed []Item) Notification {
	click := s.URL
	if len(added) > 0 && added[0].Link != "" {
		click = added[0].Link
	} else if s.Link != "" {
		click = s.Link
	}
	return formatListDiff(s, added, removed, click)
}

// costcoKeyword extracts the watched search term from a
// (template-rendered) Costco search URL's keyword param.
func costcoKeyword(renderedURL string) (string, error) {
	u, err := url.Parse(renderedURL)
	if err != nil {
		return "", fmt.Errorf("costco: bad url %q: %w", renderedURL, err)
	}
	if q := strings.TrimSpace(u.Query().Get("keyword")); q != "" {
		return q, nil
	}
	return "", fmt.Errorf("costco requires a keyword param in url (e.g. https://www.costco.ca/s?keyword=leatherman)")
}

// parseCostcoSuggestions decodes the typeahead response and
// returns its suggestion strings. A missing suggestions key
// (or non-string entries) is an error, never an empty list:
// silently recording an empty baseline for a changed shape
// would turn the real suggestions into a flood of additions
// on the next run.
func parseCostcoSuggestions(body []byte) ([]string, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("decode costco response: %w", err)
	}
	raw, ok := payload["suggestions"]
	if !ok {
		return nil, fmt.Errorf("decode costco response: no suggestions key")
	}
	var suggestions []string
	if err := json.Unmarshal(raw, &suggestions); err != nil {
		return nil, fmt.Errorf("decode costco suggestions: %w", err)
	}
	return suggestions, nil
}
