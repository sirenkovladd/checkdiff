package source

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// parcelTestServer serves body at the path the fetcher posts to
// and asserts the request shape the eTower aggregator expects.
// The caller points etowerTrackAPI at it.
func parcelTestServer(t *testing.T, body string, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q, want application/json", ct)
		}
		var req struct {
			TrackingNo string `json:"trackingNo"`
			ServerName string `json:"serverName"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		if req.TrackingNo != "7321315855234401" {
			t.Errorf("trackingNo = %q", req.TrackingNo)
		}
		if req.ServerName != defaultParcelServer {
			t.Errorf("serverName = %q, want %q", req.ServerName, defaultParcelServer)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

// parcelUseAPI points the fetcher at srv for the duration of the
// test and restores the production endpoint afterwards.
func parcelUseAPI(t *testing.T, srv *httptest.Server) {
	t.Helper()
	prev := etowerTrackAPI
	etowerTrackAPI = srv.URL
	t.Cleanup(func() { etowerTrackAPI = prev })
}

// parcelResponse is a trimmed copy of a real aggregator payload
// (17 events for one UBI -> Canada Post shipment).
const parcelResponse = `{
  "success": true,
  "code": "0",
  "data": {
    "queryTrackingNos": ["7321315855234401"],
    "missTrackingNos": [],
    "missConsignmentIds": [],
    "trackParcelEvents": [{
      "trackingNo": "7321315855234401",
      "webSites": [],
      "events": [
        {"uuid":"oqJoC8gUiYSiTfvu6yNOgw","eventCode":"CCD","eventTime":"2026-12-12 00:07:14","localTimeZone":"GMT+00:00","activity":"POST CUSTOMS EXAMINATION - GOODS RELEASED","location":"VANCOUVER"},
        {"uuid":"edjBsiEi","eventCode":"SCN","eventTime":"2026-12-11 22:37:44","localTimeZone":"EST","activity":"ITEM PROCESSED","sourceActivity":"Item processed","location":"RICHMOND"},
        {"uuid":"P5i4v6iJ","eventCode":"INF","eventTime":"2026-12-11 20:37:44","localTimeZone":"PST","activity":"EXPECTED DELIVERY DATE UPDATED","sourceActivity":"Expected delivery date updated","location":"RICHMOND"}
      ]
    }]
  }
}`

func TestParcelFetchEvents(t *testing.T) {
	srv := parcelTestServer(t, parcelResponse, http.StatusOK)
	defer srv.Close()
	parcelUseAPI(t, srv)

	s := &Source{ID: "p1", Type: "parcel", TrackingNo: "7321315855234401"}
	if err := Validate(s); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	items, err := Fetch(context.Background(), s, time.Now())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	// Newest first, so added[0] is the current status.
	wantFirst := "parcel:7321315855234401:2026-12-12 00:07:14|CCD|VANCOUVER"
	if items[0].ID != wantFirst {
		t.Errorf("items[0].ID = %q, want %q", items[0].ID, wantFirst)
	}
	if !strings.Contains(items[0].Title, "POST CUSTOMS EXAMINATION - GOODS RELEASED") {
		t.Errorf("items[0].Title = %q", items[0].Title)
	}
	if !strings.Contains(items[0].Title, "VANCOUVER") {
		t.Errorf("items[0].Title = %q, want location", items[0].Title)
	}
	if !strings.HasPrefix(items[0].Title, "2026-12-12 00:07:14") {
		t.Errorf("items[0].Title = %q, want leading timestamp", items[0].Title)
	}
	if items[1].Body != "ITEM PROCESSED (Item processed)" {
		t.Errorf("items[1].Body = %q", items[1].Body)
	}
}

func TestParcelFetchUnknownNumberIsError(t *testing.T) {
	body := `{"success":true,"code":"0","data":{"queryTrackingNos":[],
	  "missTrackingNos":["7321315855234401"],"missConsignmentIds":[],
	  "trackParcelEvents":[]}}`
	srv := parcelTestServer(t, body, http.StatusOK)
	defer srv.Close()
	parcelUseAPI(t, srv)

	s := &Source{ID: "p1", Type: "parcel", TrackingNo: "7321315855234401"}
	// An unknown number must not record an empty baseline: that
	// would turn the first real scan into a flood of additions.
	if _, err := Fetch(context.Background(), s, time.Now()); err == nil {
		t.Fatal("Fetch: want error for unknown number, got nil")
	}
}

func TestParcelFetchHTTPError(t *testing.T) {
	srv := parcelTestServer(t, "nope", http.StatusBadGateway)
	defer srv.Close()
	parcelUseAPI(t, srv)

	s := &Source{ID: "p1", Type: "parcel", TrackingNo: "7321315855234401"}
	if _, err := Fetch(context.Background(), s, time.Now()); err == nil {
		t.Fatal("Fetch: want error on 502, got nil")
	}
}

func TestParcelFetchAPIError(t *testing.T) {
	srv := parcelTestServer(t, `{"success":false,"code":"0055","message":"system error"}`, http.StatusOK)
	defer srv.Close()
	parcelUseAPI(t, srv)

	s := &Source{ID: "p1", Type: "parcel", TrackingNo: "7321315855234401"}
	if _, err := Fetch(context.Background(), s, time.Now()); err == nil {
		t.Fatal("Fetch: want error on success:false, got nil")
	}
}

func TestParcelValidate(t *testing.T) {
	s := &Source{Type: "parcel"}
	if err := Validate(s); err == nil {
		t.Fatal("Validate: want error without tracking_no")
	}
	s.TrackingNo = " 7321315855234401 "
	if err := Validate(s); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if s.ServerName != defaultParcelServer {
		t.Errorf("ServerName = %q, want default %q", s.ServerName, defaultParcelServer)
	}
}

func TestParcelNumbers(t *testing.T) {
	got := parcelNumbers("7321315855234401, 1z999aa10123456784\n7321315855234401")
	want := []string{"7321315855234401", "1Z999AA10123456784"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestParcelFormat(t *testing.T) {
	s := &Source{
		Name:       "Parcel",
		Type:       "parcel",
		TrackingNo: "7321315855234401",
		Link:       "https://t.17track.net/en#nums=7321315855234401&fc=190112",
	}
	added := []Item{
		{
			ID:    "parcel:7321315855234401:2026-12-11 22:37:44|SCN|RICHMOND",
			Title: "2026-12-11 22:37:44 · RICHMOND · ITEM PROCESSED",
			Body:  "ITEM PROCESSED (Item processed)",
		},
	}
	n := Format(context.Background(), s, added, nil)
	if !strings.Contains(n.Title, "7321315855234401") {
		t.Errorf("Title = %q, want the tracking number", n.Title)
	}
	if !strings.Contains(n.Title, "ITEM PROCESSED") {
		t.Errorf("Title = %q, want the newest event", n.Title)
	}
	if !strings.Contains(n.Body, "RICHMOND") || !strings.Contains(n.Body, "ITEM PROCESSED") {
		t.Errorf("Body = %q, want the new event", n.Body)
	}
	if n.Click != s.Link {
		t.Errorf("Click = %q, want the source link %q", n.Click, s.Link)
	}
	if n.Tags != "package" {
		t.Errorf("Tags = %q, want package", n.Tags)
	}

	// No link set: fall back to a 17track URL built from the number.
	s.Link = ""
	n = Format(context.Background(), s, added, nil)
	if !strings.Contains(n.Click, "t.17track.net/en#nums=7321315855234401") {
		t.Errorf("Click = %q, want 17track fallback", n.Click)
	}
}
