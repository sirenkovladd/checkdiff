package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// costcoTestServer returns an httptest server that asserts the
// fetcher sends the Canada headers Costco's gateway requires,
// then replies with body. The caller swaps costcoSuggestAPI to
// point at it (the production endpoint needs the real
// gateway; tests must not touch it).
func costcoTestServer(t *testing.T, body string, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("client-identifier"); got != "168287ea-1201-45f6-9b45-5bbea49f8ee7" {
			t.Errorf("client-identifier = %q", got)
		}
		if got := r.Header.Get("client_id"); got != "CABC" {
			t.Errorf("client_id = %q", got)
		}
		if got := r.Header.Get("locale"); got != "en-CA" {
			t.Errorf("locale = %q", got)
		}
		if got := r.Header.Get("searchResultProvider"); got != "GRS" {
			t.Errorf("searchResultProvider = %q", got)
		}
		if got := r.URL.Query().Get("searchTerm"); got != "leatherman" {
			t.Errorf("searchTerm = %q, want %q", got, "leatherman")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func costcoTestSource() *Source {
	return &Source{
		ID:   "costco-ca-leatherman",
		Name: "Costco Canada — Leatherman",
		Type: "costco",
		URL:  "https://www.costco.ca/s?keyword=leatherman",
	}
}

func TestCostcoFetchSuggestions(t *testing.T) {
	// Duplicates and blank entries must collapse to one item
	// per unique non-blank term.
	srv := costcoTestServer(t, `{"suggestions":["leatherman","leatherman multitool","leatherman","  ","leatherman wave+"]}`, 200)
	defer srv.Close()
	old := costcoSuggestAPI
	costcoSuggestAPI = srv.URL
	defer func() { costcoSuggestAPI = old }()

	items, err := (costcoFetcher{}).Fetch(context.Background(), costcoTestSource(), time.Now())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	want := []string{"leatherman", "leatherman multitool", "leatherman wave+"}
	if len(items) != len(want) {
		t.Fatalf("got %d items %v, want %d %v", len(items), items, len(want), want)
	}
	for i, w := range want {
		if items[i].ID != w || items[i].Title != w {
			t.Errorf("item %d = %+v, want ID==Title==%q", i, items[i], w)
		}
		if items[i].Link != "" {
			t.Errorf("item %d has unexpected Link %q", i, items[i].Link)
		}
	}
}

func TestCostcoFetchEmpty(t *testing.T) {
	// Zero suggestions is the normal "nothing in the catalog"
	// state: an empty item list, NOT an error, so the daemon
	// records a quiet baseline instead of warning every tick.
	srv := costcoTestServer(t, `{"suggestions":[]}`, 200)
	defer srv.Close()
	old := costcoSuggestAPI
	costcoSuggestAPI = srv.URL
	defer func() { costcoSuggestAPI = old }()

	items, err := (costcoFetcher{}).Fetch(context.Background(), costcoTestSource(), time.Now())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("got %d items, want 0", len(items))
	}
}

func TestCostcoFetchServerError(t *testing.T) {
	// A rotated client-identifier surfaces as 401: loud fetch
	// error, no baseline change.
	srv := costcoTestServer(t, `{"error":"Missing credentials"}`, 401)
	defer srv.Close()
	old := costcoSuggestAPI
	costcoSuggestAPI = srv.URL
	defer func() { costcoSuggestAPI = old }()

	if _, err := (costcoFetcher{}).Fetch(context.Background(), costcoTestSource(), time.Now()); err == nil {
		t.Fatal("expected error for 401, got nil")
	}
}

func TestCostcoFetchMissingKey(t *testing.T) {
	// A shape change (no suggestions key) must fail loudly,
	// never record a fake empty baseline that would flood
	// "removed" on the next run.
	srv := costcoTestServer(t, `{"foo":1}`, 200)
	defer srv.Close()
	old := costcoSuggestAPI
	costcoSuggestAPI = srv.URL
	defer func() { costcoSuggestAPI = old }()

	if _, err := (costcoFetcher{}).Fetch(context.Background(), costcoTestSource(), time.Now()); err == nil {
		t.Fatal("expected error for missing suggestions key, got nil")
	}
}

func TestCostcoValidate(t *testing.T) {
	f := costcoFetcher{}
	if err := f.Validate(&Source{ID: "x", Type: "costco"}); err == nil {
		t.Error("expected error for missing URL, got nil")
	}
	if err := f.Validate(&Source{ID: "x", Type: "costco", URL: "https://www.costco.ca/s"}); err == nil {
		t.Error("expected error for URL without keyword param, got nil")
	}
	s := costcoTestSource()
	if err := f.Validate(s); err != nil {
		t.Errorf("Validate: %v", err)
	}
}

func TestCostcoFormat(t *testing.T) {
	s := costcoTestSource()
	added := []Item{{ID: "leatherman multitool", Title: "leatherman multitool"}}
	n := (costcoFetcher{}).Format(context.Background(), s, added, nil)
	if !strings.Contains(n.Title, "1 added, 0 removed") {
		t.Errorf("Title = %q, want it to contain %q", n.Title, "1 added, 0 removed")
	}
	if n.Click != s.URL {
		t.Errorf("Click = %q, want source URL %q", n.Click, s.URL)
	}
	if !strings.Contains(n.Body, "leatherman multitool") {
		t.Errorf("Body = %q, want it to list the new suggestion", n.Body)
	}
}
