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

const track17TestCookies = "uid=abc; _yq_rc_=def; csrf_token=csrf123; v5_Culture=en"

// track17Mock wires both account endpoints to httptest servers
// and restores the production vars after the test.
type track17Mock struct {
	order *httptest.Server
	rest  *httptest.Server
}

func newTrack17Mock(t *testing.T, orderHandler, restHandler http.HandlerFunc) *track17Mock {
	t.Helper()
	m := &track17Mock{
		order: httptest.NewServer(orderHandler),
		rest:  httptest.NewServer(restHandler),
	}
	prevOrder, prevRest := track17OrderAPI, track17RestAPI
	track17OrderAPI, track17RestAPI = m.order.URL, m.rest.URL
	t.Cleanup(func() {
		track17OrderAPI, track17RestAPI = prevOrder, prevRest
		m.order.Close()
		m.rest.Close()
	})
	return m
}

const track17OrderPage1 = `{
  "pageInfo": {"Page": 1, "PerPage": 0, "TotalCount": 3},
  "Json": [
    {
      "FTrackInfoId": "7540635315194418277",
      "FTrackNo": "1222622033378399",
      "FFirstCarrier": 190086,
      "FSecondCarrier": 0,
      "FLastEvent": "{\"a\":\"2026-12-21 10:43\",\"c\":\"Shenzhen\",\"z\":\"Parcel processed at Shenzhen Sorting Centre.\",\"dd\":{\"d\":\"2026-12-21\",\"t\":\"10:43:00\"},\"ps\":\"OriginalWarehouseProcess\"}",
      "FPackageState": 10,
      "FIsArchived": false,
      "FRemark": "WUBEN flashlight",
      "tag": 2,
      "FCreateTime": "2026-12-21 04:32:27"
    },
    {
      "FTrackInfoId": "7540635315194418278",
      "FTrackNo": "RR123456789CN",
      "FFirstCarrier": 3011,
      "FSecondCarrier": 0,
      "FLastEvent": "",
      "FPackageState": 0,
      "FIsArchived": false,
      "FRemark": "",
      "tag": 0,
      "FCreateTime": "2026-12-20 04:32:27"
    }
  ],
  "Code": 0
}`

const track17OrderPage2 = `{
  "pageInfo": {"Page": 2, "PerPage": 0, "TotalCount": 3},
  "Json": [],
  "Code": 0
}`

const track17RestRespJSON = `{
  "id": 190086,
  "shipments": [
    {
      "code": 200,
      "number": "1222622033378399",
      "carrier": 190086,
      "carrier_final": null,
      "shipment": {
        "latest_status": {"status": "InTransit", "sub_status": "InTransit_Other"},
        "latest_event": {
          "time_iso": "2026-12-21T10:43:00+08:00",
          "time_utc": "2026-12-21T02:43:00Z",
          "description": "Parcel processed at Shenzhen Sorting Centre.",
          "location": "Shenzhen",
          "sub_status": "InTransit_Other"
        },
        "tracking": {
          "providers": [
            {
              "provider": {"key": 190086, "name": "Wanb Express"},
              "events": [
                {
                  "time_iso": "2026-12-21T10:43:00+08:00",
                  "time_utc": "2026-12-21T02:43:00Z",
                  "description": "Parcel processed at Shenzhen Sorting Centre.",
                  "location": "Shenzhen",
                  "stage": null,
                  "sub_status": "InTransit_Other",
                  "time_raw": {"date": "2026-12-21", "time": "10:43:00"}
                },
                {
                  "time_iso": "2026-12-20T02:29:11+08:00",
                  "time_utc": "2026-12-19T18:29:11Z",
                  "description": "Parcel received at Shenzhen Sorting Centre.",
                  "location": "Shenzhen",
                  "stage": "PickedUp",
                  "sub_status": "InTransit_PickedUp",
                  "time_raw": {"date": "2026-12-20", "time": "02:29:11"}
                },
                {
                  "time_iso": "2026-12-10T20:28:32+08:00",
                  "time_utc": "2026-12-10T12:28:32Z",
                  "description": "Parcel Data Received",
                  "location": null,
                  "stage": "InfoReceived",
                  "sub_status": "InfoReceived",
                  "time_raw": {"date": "2026-12-10", "time": "20:28:32"}
                }
              ]
            }
          ]
        }
      }
    },
    {
      "code": 200,
      "number": "RR123456789CN",
      "carrier": 3011,
      "shipment": {
        "latest_status": {"status": "InfoReceived", "sub_status": "InfoReceived"},
        "tracking": {"providers": []}
      }
    }
  ],
  "meta": {"code": 200, "message": "Ok"}
}`

func TestTrack17FetchItems(t *testing.T) {
	var listCalls, restCalls int
	newTrack17Mock(t,
		func(w http.ResponseWriter, r *http.Request) {
			listCalls++
			if r.Header.Get("Cookie") != track17TestCookies {
				t.Errorf("cookie = %q", r.Header.Get("Cookie"))
			}
			if r.Header.Get("Origin") != "https://admin.17track.net" {
				t.Errorf("Origin = %q", r.Header.Get("Origin"))
			}
			if r.Header.Get("X-CSRF-Token") != "csrf123" {
				t.Errorf("csrf = %q", r.Header.Get("X-CSRF-Token"))
			}
			var req struct {
				Method string `json:"method"`
				Param  struct {
					Page int `json:"Page"`
				} `json:"param"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode list request: %v", err)
			}
			if req.Method != "GetTrackInfoList" {
				t.Errorf("method = %q", req.Method)
			}
			if req.Param.Page == 1 {
				_, _ = w.Write([]byte(track17OrderPage1))
			} else {
				_, _ = w.Write([]byte(track17OrderPage2))
			}
		},
		func(w http.ResponseWriter, r *http.Request) {
			restCalls++
			if r.Header.Get("Origin") != "https://admin.17track.net" {
				t.Errorf("rest Origin = %q", r.Header.Get("Origin"))
			}
			var req track17RestReq
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode rest request: %v", err)
			}
			if len(req.Data) != 2 {
				t.Errorf("batch size = %d, want 2", len(req.Data))
			}
			_, _ = w.Write([]byte(track17RestRespJSON))
		},
	)

	s := &Source{ID: "track17", Type: "track17", Cookies: track17TestCookies}
	if err := Validate(s); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if s.URL != defaultTrack17URL {
		t.Errorf("default URL = %q", s.URL)
	}
	items, err := Fetch(context.Background(), s, time.Now())
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if listCalls != 2 {
		t.Errorf("list calls = %d, want 2 (paginated)", listCalls)
	}
	if restCalls != 1 {
		t.Errorf("rest calls = %d, want 1", restCalls)
	}

	byID := map[string]Item{}
	for _, it := range items {
		byID[it.ID] = it
	}
	// 3 events + status + memo/tag + parcel for #1; status + parcel for #2 = 8
	if len(items) != 8 {
		t.Fatalf("got %d items, want 8:\n%v", len(items), items)
	}
	evID := "track17:1222622033378399:event|2026-12-21T02:43:00Z|InTransit_Other|Shenzhen"
	ev, ok := byID[evID]
	if !ok {
		t.Fatalf("missing event item %q; got %v", evID, keysOf(byID))
	}
	if !strings.Contains(ev.Title, "Shenzhen") || !strings.Contains(ev.Title, "Parcel processed") {
		t.Errorf("event title = %q", ev.Title)
	}
	if ev.Link != "https://t.17track.net/en#nums=1222622033378399&fc=190086&sc=0" {
		t.Errorf("event link = %q", ev.Link)
	}

	statusID := "track17:1222622033378399:status|InTransit"
	st, ok := byID[statusID]
	if !ok {
		t.Fatalf("missing status item %q", statusID)
	}
	if !strings.Contains(st.Title, "In Transit · In Transit · Other") {
		t.Errorf("status title = %q", st.Title)
	}

	metaID := "track17:1222622033378399:meta|tag=2|remark=WUBEN flashlight"
	if _, ok := byID[metaID]; !ok {
		t.Errorf("missing meta item %q", metaID)
	}
	if second, ok := byID["track17:RR123456789CN:parcel|3011"]; !ok {
		t.Errorf("missing second parcel marker; got %v", keysOf(byID))
	} else if second.Link != "https://t.17track.net/en#nums=RR123456789CN&fc=3011&sc=0" {
		t.Errorf("second parcel link = %q", second.Link)
	}

	// First item for parcel #1 must be its newest event.
	if !strings.HasPrefix(items[0].ID, "track17:1222622033378399:event|") {
		t.Errorf("items[0] = %q, want newest event first", items[0].ID)
	}
}

func TestTrack17FetchErrors(t *testing.T) {
	t.Run("session expired business code", func(t *testing.T) {
		newTrack17Mock(t,
			func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"Code":-6,"Message":"not login"}`))
			},
			func(w http.ResponseWriter, r *http.Request) {
				t.Fatal("rest endpoint should not be called")
			},
		)
		s := &Source{ID: "p", Type: "track17", Cookies: track17TestCookies}
		if _, err := Fetch(context.Background(), s, time.Now()); err == nil || !strings.Contains(err.Error(), "expired") {
			t.Fatalf("err = %v, want session-expired hint", err)
		}
	})

	t.Run("detail risk-control falls back to list", func(t *testing.T) {
		newTrack17Mock(t,
			func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(track17OrderPage1))
			},
			func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"shipments":[],"meta":{"code":-14,"message":""}}`))
			},
		)
		s := &Source{ID: "p", Type: "track17", Cookies: track17TestCookies}
		items, err := Fetch(context.Background(), s, time.Now())
		if err != nil {
			t.Fatalf("Fetch: %v, want list fallback to succeed", err)
		}
		found := false
		for _, it := range items {
			if strings.Contains(it.ID, "track17:1222622033378399:event|") && strings.Contains(it.Title, "Parcel processed at Shenzhen Sorting Centre.") {
				found = true
			}
		}
		if !found {
			t.Fatalf("fallback latest-event item missing; items=%v", items)
		}
		foundStatus := false
		for _, it := range items {
			if it.ID == "track17:1222622033378399:status|InTransit" {
				foundStatus = true
			}
		}
		if !foundStatus {
			t.Fatalf("fallback status item missing; items=%v", items)
		}
	})

	t.Run("http 401", func(t *testing.T) {
		newTrack17Mock(t,
			func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			},
			func(w http.ResponseWriter, r *http.Request) { t.Fatal("rest should not be called") },
		)
		s := &Source{ID: "p", Type: "track17", Cookies: track17TestCookies}
		if _, err := Fetch(context.Background(), s, time.Now()); err == nil || !strings.Contains(err.Error(), "expired") {
			t.Fatalf("err = %v, want session-expired hint", err)
		}
	})
}

func TestTrack17Validate(t *testing.T) {
	s := &Source{Type: "track17"}
	if err := Validate(s); err == nil {
		t.Fatal("Validate: want error without cookies")
	}
	s.Cookies = track17TestCookies
	if err := Validate(s); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if s.URL != defaultTrack17URL {
		t.Errorf("URL = %q, want %q", s.URL, defaultTrack17URL)
	}
}

func TestTrack17Format(t *testing.T) {
	s := &Source{ID: "p", Type: "track17", URL: defaultTrack17URL}
	ev := Item{
		ID:    "track17:1222622033378399:event|2026-12-21T02:43:00Z|InTransit_Other|Shenzhen",
		Title: "1222622033378399 · 2026-12-21 10:43 · Shenzhen · Parcel processed at Shenzhen Sorting Centre.",
		Body:  "Parcel processed at Shenzhen Sorting Centre. (Wanb Express)",
		Link:  "https://t.17track.net/en#nums=1222622033378399&fc=190086&sc=0",
	}
	st := Item{
		ID:    "track17:1222622033378399:status|InTransit|InTransit_Other",
		Title: "1222622033378399 · In Transit · In Transit · Other",
		Body:  "InTransit / InTransit_Other",
		Link:  ev.Link,
	}
	n := Format(context.Background(), s, []Item{st, ev}, nil)
	if !strings.HasPrefix(n.Title, "📦 1222622033378399") {
		t.Errorf("title = %q", n.Title)
	}
	if !strings.Contains(n.Body, "2 update(s)") || !strings.Contains(n.Body, ev.Title) || !strings.Contains(n.Body, st.Title) {
		t.Errorf("body = %q", n.Body)
	}
	if n.Click != ev.Link {
		t.Errorf("click = %q, want %q", n.Click, ev.Link)
	}
	if n.Tags != "package" {
		t.Errorf("tags = %q", n.Tags)
	}

	// Removal-only diff is suppressed entirely.
	if got := Format(context.Background(), s, nil, []Item{ev}); got.Title != "" || got.Body != "" {
		t.Errorf("removal-only format = %+v, want empty", got)
	}

	// More than 3 additions gets high priority.
	many := make([]Item, 4)
	for i := range many {
		many[i] = ev
	}
	if p := Format(context.Background(), s, many, nil).Priority; p != "high" {
		t.Errorf("priority = %q, want high", p)
	}
}

func keysOf(m map[string]Item) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
