package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"
)

// track17Fetcher implements the Fetcher interface for the
// "track17" source type: every parcel attached to a 17TRACK
// buyer account (admin.17track.net/buyer/dashboard), with the
// full event log for each parcel.
//
// The official 17TRACK Tracking API (api.17track.net/track/v2.x)
// is a separate business product: it only sees numbers that were
// registered with an API key, not the parcels a user attaches in
// the buyer dashboard. The buyer dashboard itself talks to two
// cookie-authenticated account endpoints:
//
//   - POST https://buyer.17track.net/orderapi/call
//     (method GetTrackInfoList) lists every parcel attached to
//     the account, with memo (FRemark), category tag and the
//     carrier codes.
//   - POST https://t.17track.net/track/restapi
//     returns the full per-provider event history and latest
//     status for up to a batch of parcels.
//
// Both endpoints accept the account's session Cookie header
// (uid, _yq_rc_, csrf_token from a logged-in admin.17track.net
// session) sent with an Origin/Referer of admin.17track.net.
// The user provides that Cookie header via `cookies`; the
// helper script ~/ai/scripts/track17 refreshes it from Brave.
//
// Diff semantics: one Item per event (stable ID built from
// time_utc + sub_status + location), one per parcel status
// (track17:<num>:status|<status>|<sub_status>), one for a
// non-empty memo/category, and one "tracking added" item per
// parcel. New scans, customs releases, status changes, delivered
// notices and memo edits notify once; wording edits keep the
// same ID. Removals are ignored (archived/deleted parcels and
// cleared memos should not page the user).
type track17Fetcher struct{}

// Type returns the registry key for this fetcher.
func (track17Fetcher) Type() string { return "track17" }

// Endpoints are vars, not consts, so tests can point the fetcher
// at an httptest server.
var (
	track17OrderAPI = "https://buyer.17track.net/orderapi/call"
	track17RestAPI  = "https://t.17track.net/track/restapi"
)

const defaultTrack17URL = "https://admin.17track.net/buyer/shipment"
const defaultTrack17UA = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36"

// track17ListReq is the envelope the buyer micro-app posts to
// orderapi/call. Version 1.0 and the GetTrackInfoList method are
// what the dashboard itself sends.
type track17ListReq struct {
	Version  string `json:"version"`
	TimeZone int    `json:"timeZoneOffset"`
	Method   string `json:"method"`
	Param    any    `json:"param"`
}

type track17ListParam struct {
	PackageState string `json:"PackageState"`
	IsArchived   bool   `json:"IsArchived"`
	Page         int    `json:"Page"`
	OrderBy      int    `json:"ob"`
}

// track17ListResp is the orderapi/call response. Field names
// keep the server's upper-case JSON keys.
type track17ListResp struct {
	PageInfo struct {
		Page       int `json:"Page"`
		PerPage    int `json:"PerPage"`
		TotalCount int `json:"TotalCount"`
	} `json:"pageInfo"`
	Json []track17Parcel `json:"Json"`
	Code int             `json:"Code"`
	Msg  string          `json:"Message"`
}

// track17Parcel is one row of the account's tracking list. Only
// the fields the fetcher needs are decoded (plus FLastEvent as a
// fallback when the detail endpoint has nothing yet).
type track17Parcel struct {
	InfoID      string `json:"FTrackInfoId"`
	Number      string `json:"FTrackNo"`
	FirstCar    int    `json:"FFirstCarrier"`
	SecondCar   int    `json:"FSecondCarrier"`
	LastEvent   string `json:"FLastEvent"`
	PackageStat int    `json:"FPackageState"`
	Archived    bool   `json:"FIsArchived"`
	Remark      string `json:"FRemark"`
	Tag         int    `json:"tag"`
	CreateTime  string `json:"FCreateTime"`
}

// track17LastEvent is the JSON string stored in FLastEvent.
type track17LastEvent struct {
	Time  string `json:"a"`
	Place string `json:"c"`
	Desc  string `json:"z"`
	Raw   struct {
		Date string `json:"d"`
		Time string `json:"t"`
		TZ   string `json:"tz"`
	} `json:"dd"`
	Stage string `json:"ps"`
}

// track17RestReq is the body for t.17track.net/track/restapi.
// The browser app sends a fingerprint in Sign; the endpoint
// accepts an empty sign as long as the Origin/Referer match the
// admin dashboard.
type track17RestReq struct {
	Data     []track17RestNum `json:"data"`
	Guid     string           `json:"guid"`
	TimeZone int              `json:"timeZoneOffset"`
	Sign     string           `json:"sign"`
}

type track17RestNum struct {
	Num string `json:"num"`
	FC  int    `json:"fc"`
	SC  int    `json:"sc"`
}

type track17RestResp struct {
	ID        int             `json:"id"`
	Shipments []track17Detail `json:"shipments"`
	Meta      struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"meta"`
}

type track17Detail struct {
	Code         int    `json:"code"`
	Number       string `json:"number"`
	Carrier      int    `json:"carrier"`
	CarrierFinal int    `json:"carrier_final"`
	Shipment     struct {
		LatestStatus struct {
			Status    string `json:"status"`
			SubStatus string `json:"sub_status"`
		} `json:"latest_status"`
		LatestEvent track17Event `json:"latest_event"`
		Tracking    struct {
			Providers []struct {
				Provider struct {
					Key  int    `json:"key"`
					Name string `json:"name"`
				} `json:"provider"`
				LatestSyncStatus string         `json:"latest_sync_status"`
				Events           []track17Event `json:"events"`
			} `json:"providers"`
		} `json:"tracking"`
	} `json:"shipment"`
}

type track17Event struct {
	TimeISO     string `json:"time_iso"`
	TimeUTC     string `json:"time_utc"`
	Description string `json:"description"`
	Location    string `json:"location"`
	Stage       string `json:"stage"`
	SubStatus   string `json:"sub_status"`
	TimeRaw     struct {
		Date string `json:"date"`
		Time string `json:"time"`
	} `json:"time_raw"`
}

// Fetch lists every non-archived parcel in the account, then
// pulls the full event history for them in batches.
func (track17Fetcher) Fetch(ctx context.Context, s *Source, now time.Time) ([]Item, error) {
	cookies := strings.TrimSpace(s.Cookies)
	if cookies == "" {
		return nil, fmt.Errorf("track17 requires cookies (logged-in admin.17track.net Cookie header)")
	}
	client := &http.Client{Timeout: 30 * time.Second}

	parcels, err := track17FetchList(ctx, client, s, cookies)
	if err != nil {
		return nil, err
	}
	if len(parcels) == 0 {
		if fetchVerbose {
			log.Printf("[%s] track17: account has no parcels", s.ID)
		}
		return nil, nil
	}

	details, detailErr := track17FetchDetails(ctx, client, s, cookies, parcels)
	if details == nil {
		details = make(map[string]track17Detail)
	}
	if detailErr != nil {
		// t.17track.net's detail endpoint rejects some datacenter IPs
		// with code -4/-14 even though orderapi/call works. The list
		// row still carries the latest event, status and memo, so
		// keep tracking instead of failing the whole source.
		if fetchVerbose {
			log.Printf("[%s] track17 detail lookup unavailable (%v); using the list's latest event/status", s.ID, detailErr)
		}
	}

	items := track17BuildItems(parcels, details)
	if fetchVerbose {
		log.Printf("[%s] track17 fetch ok: %d parcels, %d items", s.ID, len(parcels), len(items))
	}
	return items, nil
}

func track17FetchList(ctx context.Context, client *http.Client, s *Source, cookies string) ([]track17Parcel, error) {
	var all []track17Parcel
	for page := 1; page <= 50; page++ {
		body, err := json.Marshal(track17ListReq{
			Version:  "1.0",
			TimeZone: 0,
			Method:   "GetTrackInfoList",
			Param: track17ListParam{
				PackageState: "",
				IsArchived:   false,
				Page:         page,
				OrderBy:      2, // createNumberTime-desc, same as the dashboard
			},
		})
		if err != nil {
			return nil, err
		}
		if fetchVerbose {
			log.Printf("[%s] track17 fetch: POST %s page %d", s.ID, track17OrderAPI, page)
		}
		raw, err := track17Post(ctx, client, track17OrderAPI, s, cookies, body)
		if err != nil {
			return nil, err
		}
		var resp track17ListResp
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, fmt.Errorf("parse 17track list response: %w", err)
		}
		if resp.Code != 0 {
			return nil, track17APIError("list", resp.Code, resp.Msg)
		}
		all = append(all, resp.Json...)
		if len(resp.Json) == 0 {
			break
		}
		if resp.PageInfo.TotalCount > 0 && len(all) >= resp.PageInfo.TotalCount {
			break
		}
	}
	return all, nil
}

func track17FetchDetails(ctx context.Context, client *http.Client, s *Source, cookies string, parcels []track17Parcel) (map[string]track17Detail, error) {
	out := make(map[string]track17Detail, len(parcels))
	const batch = 10 // the buyer dashboard polls 10 at a time (wh)
	for i := 0; i < len(parcels); i += batch {
		end := i + batch
		if end > len(parcels) {
			end = len(parcels)
		}
		req := track17RestReq{
			Data:     make([]track17RestNum, 0, end-i),
			Guid:     "",
			TimeZone: 0,
			Sign:     "",
		}
		for _, p := range parcels[i:end] {
			req.Data = append(req.Data, track17RestNum{
				Num: strings.TrimSpace(p.Number),
				FC:  p.FirstCar,
				SC:  p.SecondCar,
			})
		}
		body, err := json.Marshal(req)
		if err != nil {
			return nil, err
		}
		if fetchVerbose {
			log.Printf("[%s] track17 fetch: POST %s batch %d..%d", s.ID, track17RestAPI, i+1, end)
		}
		raw, err := track17Post(ctx, client, track17RestAPI, s, cookies, body)
		if err != nil {
			return nil, err
		}
		var resp track17RestResp
		if err := json.Unmarshal(raw, &resp); err != nil {
			return nil, fmt.Errorf("parse 17track detail response: %w", err)
		}
		if resp.Meta.Code != 0 && resp.Meta.Code != 200 {
			return out, track17APIError("detail", resp.Meta.Code, resp.Meta.Message)
		}
		for _, d := range resp.Shipments {
			if d.Number != "" {
				out[strings.ToUpper(strings.TrimSpace(d.Number))] = d
			}
		}
	}
	return out, nil
}

func track17Post(ctx context.Context, client *http.Client, endpoint string, s *Source, cookies string, body []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Cookie", cookies)
	req.Header.Set("Origin", "https://admin.17track.net")
	req.Header.Set("Referer", "https://admin.17track.net/buyer/shipment")
	req.Header.Set("User-Agent", defaultTrack17UA)
	if csrf := cookieValue(cookies, "csrf_token"); csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return nil, fmt.Errorf("POST %s: %s — 17track session cookie may be expired; run ./scripts/track17 --refresh", endpoint, resp.Status)
		}
		return nil, fmt.Errorf("POST %s: %s", endpoint, resp.Status)
	}
	return raw, nil
}

func track17APIError(what string, code int, msg string) error {
	if msg == "" {
		msg = "no message"
	}
	switch code {
	case -6, -10:
		return fmt.Errorf("17track %s lookup failed (code %d: %s) — session cookie may be expired; run ./scripts/track17 --refresh", what, code, msg)
	case -14:
		return fmt.Errorf("17track %s lookup failed (code %d: %s) — risk control rejected this client (detail endpoint)", what, code, msg)
	default:
		return fmt.Errorf("17track %s lookup failed (code %d): %s", what, code, msg)
	}
}

func cookieValue(cookies, name string) string {
	for _, part := range strings.Split(cookies, ";") {
		part = strings.TrimSpace(part)
		k, v, ok := strings.Cut(part, "=")
		if ok && strings.TrimSpace(k) == name {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// track17Link builds the 17TRACK tracking URL with the carrier
// codes so 17TRACK does not have to re-detect the carrier (its
// auto-detection often misses Chinese forwarders like Wanb).
func track17Link(num string, firstCar, secondCar int) string {
	link := "https://t.17track.net/en#nums=" + num
	if firstCar > 0 {
		link += fmt.Sprintf("&fc=%d&sc=%d", firstCar, secondCar)
	}
	return link
}

// track17BuildItems turns the list rows and detail payloads into
// diffable Items: events (newest first), status, memo/tag, and
// a parcel-added marker.
func track17BuildItems(parcels []track17Parcel, details map[string]track17Detail) []Item {
	items := make([]Item, 0, len(parcels)*4)
	seen := make(map[string]bool)
	add := func(it Item) {
		if it.ID == "" || seen[it.ID] {
			return
		}
		seen[it.ID] = true
		items = append(items, it)
	}

	for _, p := range parcels {
		num := strings.ToUpper(strings.TrimSpace(p.Number))
		if num == "" {
			continue
		}
		link := track17Link(num, p.FirstCar, p.SecondCar)
		d := details[num]
		status := strings.TrimSpace(d.Shipment.LatestStatus.Status)
		subStatus := strings.TrimSpace(d.Shipment.LatestStatus.SubStatus)
		if status == "" {
			status = track17PackageState(p.PackageStat)
		}

		carrierName := ""
		providers := d.Shipment.Tracking.Providers
		if carrierName == "" {
			for _, prov := range providers {
				if n := strings.TrimSpace(prov.Provider.Name); n != "" {
					carrierName = n
					break
				}
			}
		}
		if carrierName == "" && p.FirstCar > 0 {
			carrierName = fmt.Sprintf("carrier %d", p.FirstCar)
		}

		// Events across all providers, newest first, deduped by ID.
		var events []track17Event
		var eventProviders []string
		for _, prov := range providers {
			for _, ev := range prov.Events {
				events = append(events, ev)
				eventProviders = append(eventProviders, strings.TrimSpace(prov.Provider.Name))
			}
		}
		sort.SliceStable(events, func(i, j int) bool {
			return events[i].TimeUTC > events[j].TimeUTC
		})
		for idx, ev := range events {
			stamp := track17Stamp(ev)
			idTime := strings.TrimSpace(ev.TimeUTC)
			if idTime == "" {
				idTime = stamp
			}
			if idTime == "" {
				continue
			}
			desc := strings.TrimSpace(ev.Description)
			loc := strings.TrimSpace(ev.Location)
			sub := strings.TrimSpace(ev.SubStatus)
			id := fmt.Sprintf("track17:%s:event|%s|%s|%s", num, idTime, sub, loc)
			var parts []string
			parts = append(parts, num)
			if stamp != "" {
				parts = append(parts, stamp)
			}
			if loc != "" {
				parts = append(parts, loc)
			}
			if desc != "" {
				parts = append(parts, desc)
			}
			body := desc
			if idx < len(eventProviders) && eventProviders[idx] != "" {
				if body != "" {
					body = fmt.Sprintf("%s (%s)", body, eventProviders[idx])
				} else {
					body = eventProviders[idx]
				}
			}
			add(Item{ID: id, Title: strings.Join(parts, " · "), Body: body, Link: link})
		}

		// Fallback event when the detail response is empty (e.g.
		// a number the carrier has not answered for yet).
		if len(events) == 0 && strings.TrimSpace(p.LastEvent) != "" {
			var le track17LastEvent
			if err := json.Unmarshal([]byte(p.LastEvent), &le); err == nil {
				desc := strings.TrimSpace(le.Desc)
				loc := strings.TrimSpace(le.Place)
				stamp := strings.TrimSpace(le.Time)
				if stamp == "" && le.Raw.Date != "" {
					stamp = le.Raw.Date + " " + strings.TrimSpace(le.Raw.Time)
				}
				idPart := strings.TrimSpace(le.Raw.Date + "T" + le.Raw.Time)
				if idPart == "T" || idPart == "" {
					idPart = stamp
				}
				if idPart != "" && desc != "" {
					id := fmt.Sprintf("track17:%s:event|%s|%s|%s", num, idPart, le.Stage, loc)
					parts := []string{num}
					if stamp != "" {
						parts = append(parts, strings.TrimSpace(stamp))
					}
					if loc != "" {
						parts = append(parts, loc)
					}
					parts = append(parts, desc)
					add(Item{ID: id, Title: strings.Join(parts, " · "), Body: desc, Link: link})
				}
			}
		}

		if status != "" {
			id := fmt.Sprintf("track17:%s:status|%s", num, status)
			title := fmt.Sprintf("%s · %s", num, track17StatusLabel(status, subStatus))
			body := status
			if subStatus != "" {
				body = status + " / " + subStatus
			}
			add(Item{ID: id, Title: title, Body: body, Link: link})
		}

		remark := strings.TrimSpace(p.Remark)
		if remark != "" || p.Tag != 0 {
			id := fmt.Sprintf("track17:%s:meta|tag=%d|remark=%s", num, p.Tag, remark)
			var parts []string
			parts = append(parts, num)
			if remark != "" {
				parts = append(parts, "memo: "+remark)
			}
			if p.Tag != 0 {
				parts = append(parts, fmt.Sprintf("tag %d", p.Tag))
			}
			add(Item{ID: id, Title: strings.Join(parts, " · "), Body: remark, Link: link})
		}

		// Stable marker for the parcel itself, so adding a parcel
		// to the account notifies even before it has any events.
		parcelID := fmt.Sprintf("track17:%s:parcel|%d", num, p.FirstCar)
		parcelTitle := num
		if carrierName != "" {
			parcelTitle = num + " · " + carrierName
		}
		add(Item{ID: parcelID, Title: parcelTitle, Body: "Tracking added", Link: link})
	}
	return items
}

func track17Stamp(ev track17Event) string {
	if ev.TimeRaw.Date != "" {
		stamp := ev.TimeRaw.Date
		if t := strings.TrimSpace(ev.TimeRaw.Time); t != "" {
			if len(t) >= 5 {
				t = t[:5]
			}
			stamp += " " + t
		}
		return stamp
	}
	if ev.TimeISO != "" {
		if t, err := time.Parse(time.RFC3339, ev.TimeISO); err == nil {
			return t.Format("2006-01-02 15:04")
		}
		return strings.ReplaceAll(ev.TimeISO, "T", " ")
	}
	return strings.TrimSpace(ev.TimeUTC)
}

func track17StatusLabel(status, sub string) string {
	s := humanizeTrack17(status)
	if sub != "" {
		s += " · " + humanizeTrack17(sub)
	}
	return s
}

// humanizeTrack17 turns "InTransit_CustomsReleased" into
// "In Transit · Customs Released".
func humanizeTrack17(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	parts := strings.Split(s, "_")
	for i, p := range parts {
		var b strings.Builder
		for j, r := range p {
			if r >= 'A' && r <= 'Z' && j > 0 {
				b.WriteByte(' ')
			}
			b.WriteRune(r)
		}
		parts[i] = b.String()
	}
	return strings.Join(parts, " · ")
}

// track17PackageState is a best-effort label for the list row's
// numeric package state when the detail endpoint has no status
// yet. Known values match the buyer app's badge codes (10 =
// InTransit); unknown values fall back to "status <n>".
func track17PackageState(n int) string {
	switch n {
	case 0:
		return "NotFound"
	case 5:
		return "InfoReceived"
	case 10:
		return "InTransit"
	case 20:
		return "Expired"
	case 30:
		return "AvailableForPickup"
	case 32:
		return "OutForDelivery"
	case 35:
		return "DeliveryFailure"
	case 40:
		return "Delivered"
	case 50:
		return "Exception"
	default:
		return fmt.Sprintf("status %d", n)
	}
}

// Validate requires a logged-in 17track session cookie and
// defaults the dashboard URL used as a fallback click target.
func (track17Fetcher) Validate(s *Source) error {
	if strings.TrimSpace(s.Cookies) == "" {
		return fmt.Errorf("track17 requires cookies (logged-in admin.17track.net Cookie header; run ./scripts/track17 --refresh)")
	}
	if strings.TrimSpace(s.URL) == "" {
		s.URL = defaultTrack17URL
	}
	return nil
}

// Format builds one notification for all new events/status/memo
// items across the account. Removals are ignored (archived or
// deleted parcels and cleared memos are not change-worthy).
func (track17Fetcher) Format(ctx context.Context, s *Source, added, removed []Item) Notification {
	if len(added) == 0 {
		return Notification{}
	}
	lead := added[0]
	for _, it := range added {
		if strings.Contains(it.ID, ":event|") {
			lead = it
			break
		}
	}

	title := "📦 " + lead.Title
	if len(title) > 110 {
		title = title[:110] + "…"
	}

	priority := "default"
	if len(added) > 3 {
		priority = "high"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "17TRACK — %d update(s)\n\nNew:\n", len(added))
	for _, it := range added {
		fmt.Fprintf(&b, "  • %s\n", it.Title)
	}

	click := lead.Link
	if click == "" {
		for _, it := range added {
			if it.Link != "" {
				click = it.Link
				break
			}
		}
	}
	if click == "" {
		click = strings.TrimSpace(s.Link)
	}
	if click == "" {
		click = strings.TrimSpace(s.URL)
	}
	if !s.HideSource && click != "" {
		fmt.Fprintf(&b, "\n%s\n", click)
	}

	return Notification{
		Title:    title,
		Body:     b.String(),
		Priority: priority,
		Tags:     "package",
		Click:    click,
	}
}
