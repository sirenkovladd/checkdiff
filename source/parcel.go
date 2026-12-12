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

// parcelFetcher implements the Fetcher interface for the "parcel"
// source type: the tracking events of one (or a few) shipments,
// one Item per event, from eTower's aggregator API.
//
// eTower is the back office behind a large share of China ->
// Canada ecommerce: UBI Smart Parcel, YunExpress-style forwarders,
// and the carriers they hand off to (Canada Post last mile). Its
// shipper portal (shipper.<forwarder>.com) is a Vue SPA that
// renders nothing server-side, and the consumer front door
// (17track) is behind a Cloudflare challenge — both useless for a
// poller. The SPA's own public lookup call is not: it needs no
// session, no token, and no cookies, only a POST with the number.
// That is what this fetcher sends.
//
// Diff semantics: one Item per tracking event with a stable ID
// built from event time + event code + location, so a new scan,
// customs release, or delivery notifies once as an addition.
// Wording edits to an existing event keep the same ID and stay
// quiet. Overview entries (e.g. "expected delivery date updated")
// do notify — they are what the user acts on.
//
// An unknown number is an error, not an empty baseline: recording
// zero items would turn the first real scan into a flood of
// additions.
type parcelFetcher struct{}

// Type returns the registry key for this fetcher.
func (parcelFetcher) Type() string { return "parcel" }

// etowerTrackAPI is the aggregator lookup endpoint the shipper
// portal calls. A var, not a const, so tests can point it at an
// httptest server.
var etowerTrackAPI = "https://prod-integrator.etowertech.com/api/aggregator/v1/track/trackParcel"

// defaultParcelServer is the serverName the UBI shipper portal
// sends. Other forwarders on eTower send their own host; override
// per source with server_name.
const defaultParcelServer = "shipper.ubismartparcel.com"

// etowerResponse is the subset of the lookup payload this
// fetcher reads. The payload carries more per-event metadata
// (party IDs, source event codes, timestamps) that the
// notification has no use for.
type etowerResponse struct {
	Success bool   `json:"success"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Data    struct {
		QueryTrackingNos  []string `json:"queryTrackingNos"`
		MissTrackingNos   []string `json:"missTrackingNos"`
		TrackParcelEvents []struct {
			TrackingNo string        `json:"trackingNo"`
			Events     []etowerEvent `json:"events"`
		} `json:"trackParcelEvents"`
	} `json:"data"`
}

// etowerEvent is one scan on a shipment.
type etowerEvent struct {
	UUID           string `json:"uuid"`
	EventCode      string `json:"eventCode"`
	EventTime      string `json:"eventTime"`
	Activity       string `json:"activity"`
	SourceActivity string `json:"sourceActivity"`
	Location       string `json:"location"`
}

// Fetch POSTs the number(s) to the aggregator and returns one
// Item per tracking event.
func (parcelFetcher) Fetch(ctx context.Context, s *Source, now time.Time) ([]Item, error) {
	numbers := parcelNumbers(s.TrackingNo)
	if len(numbers) == 0 {
		return nil, fmt.Errorf("parcel requires tracking_no")
	}
	server := strings.TrimSpace(s.ServerName)
	if server == "" {
		server = defaultParcelServer
	}

	payload, err := json.Marshal(map[string]string{
		"trackingNo": strings.Join(numbers, ","),
		"serverName": server,
	})
	if err != nil {
		return nil, err
	}

	endpoint := etowerTrackAPI
	if fetchVerbose {
		log.Printf("[%s] fetch: POST %s (tracking_no=%s)", s.ID, endpoint, strings.Join(numbers, ","))
	}

	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Origin", "https://"+server)
	req.Header.Set("Referer", "https://"+server+"/")
	req.Header.Set("User-Agent", "checkdiff/0.1 (+https://github.com)")

	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("POST %s: %s", endpoint, resp.Status)
	}
	// The event history of a long international shipment is a few
	// hundred KB at most; cap well above that.
	body, err := io.ReadAll(io.LimitReader(resp.Body, 5<<20))
	if err != nil {
		return nil, err
	}

	var out etowerResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("parse tracking response: %w", err)
	}
	if !out.Success {
		return nil, fmt.Errorf("tracking lookup failed (code %s): %s", out.Code, out.Message)
	}

	items := make([]Item, 0, 16)
	seen := make(map[string]bool)
	for _, parcel := range out.Data.TrackParcelEvents {
		for _, ev := range parcel.Events {
			it := parcelEventItem(parcel.TrackingNo, ev)
			if seen[it.ID] {
				continue
			}
			seen[it.ID] = true
			items = append(items, it)
		}
	}
	if len(items) == 0 {
		if miss := out.Data.MissTrackingNos; len(miss) > 0 {
			return nil, fmt.Errorf("no tracking events yet for %s (not in the carrier's system)",
				strings.Join(miss, ", "))
		}
		return nil, fmt.Errorf("no tracking events returned (API shape may have changed)")
	}
	// Newest first, matching the carrier view, so the first line
	// of a notification is the current status.
	sort.SliceStable(items, func(i, j int) bool { return items[i].ID > items[j].ID })
	if fetchVerbose {
		log.Printf("[%s] fetch ok: %d tracking events", s.ID, len(items))
	}
	return items, nil
}

// parcelEventItem renders one event as an Item. The ID is
// "parcel:<number>:<eventTime>|<eventCode>|<location>" — readable
// in the View dialog, and sortable (newest last in the string
// order) while staying stable when the carrier rewording the
// activity text.
func parcelEventItem(trackingNo string, ev etowerEvent) Item {
	stamp := strings.TrimSpace(ev.EventTime)
	if stamp == "" {
		stamp = strings.TrimSpace(ev.UUID)
	}
	id := fmt.Sprintf("parcel:%s:%s|%s|%s", trackingNo, stamp, ev.EventCode, ev.Location)

	activity := strings.TrimSpace(ev.Activity)
	if activity == "" {
		activity = strings.TrimSpace(ev.SourceActivity)
	}
	// Title reads "<time> · <place> · <what happened>", matching
	// the leading fields of the ID.
	var parts []string
	if stamp != "" {
		parts = append(parts, stamp)
	}
	if loc := strings.TrimSpace(ev.Location); loc != "" {
		parts = append(parts, loc)
	}
	if activity != "" {
		parts = append(parts, activity)
	}
	title := strings.Join(parts, " · ")

	body := activity
	if src := strings.TrimSpace(ev.SourceActivity); src != "" && src != activity {
		body = fmt.Sprintf("%s (%s)", activity, src)
	}
	return Item{ID: id, Title: title, Body: body}
}

// parcelNumbers splits a comma/newline separated tracking_no into
// deduped upper-case numbers ("7321315855234401, 1Z…").
func parcelNumbers(raw string) []string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '\n' || r == '\r' || r == ';' || r == ' '
	})
	out := make([]string, 0, len(fields))
	seen := make(map[string]bool)
	for _, f := range fields {
		n := strings.ToUpper(strings.TrimSpace(f))
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

// Validate applies this type's defaults and checks the fields the
// fetcher needs. url is optional: the fetcher talks to the
// aggregator API, and a human tracking link belongs in link.
func (parcelFetcher) Validate(s *Source) error {
	if len(parcelNumbers(s.TrackingNo)) == 0 {
		return fmt.Errorf("parcel requires tracking_no (e.g. 7321315855234401)")
	}
	if strings.TrimSpace(s.ServerName) == "" {
		s.ServerName = defaultParcelServer
	}
	return nil
}

// Format builds the notification for a diff. A parcel's events
// only ever accumulate, so the common case is pure additions: the
// title carries the newest event ("what just happened") and the
// body lists every new scan. Click opens the tracking page.
func (parcelFetcher) Format(ctx context.Context, s *Source, added, removed []Item) Notification {
	numbers := parcelNumbers(s.TrackingNo)
	label := strings.Join(numbers, ", ")

	// Click target: the source-level link (e.g. the 17track page
	// the user subscribed from), else a plain url, else a 17track
	// link built from the numbers.
	click := strings.TrimSpace(s.Link)
	if click == "" {
		click = strings.TrimSpace(s.URL)
	}
	if click == "" && len(numbers) > 0 {
		click = "https://t.17track.net/en#nums=" + strings.Join(numbers, ",")
	}

	priority := "default"
	if len(added) > 3 {
		// A backlog (customs release often lands several scans at
		// once) is worth waking up for less quietly.
		priority = "high"
	}

	var b strings.Builder
	headline := "Tracked delivery"
	if len(added) > 0 {
		headline = added[0].Body
		if headline == "" {
			headline = added[0].Title
		}
	}
	fmt.Fprintf(&b, "%s — %s\n", label, headline)

	if len(added) > 0 {
		b.WriteString("\nNew:\n")
		for _, it := range added {
			fmt.Fprintf(&b, "  • %s\n", it.Title)
		}
	}
	if len(removed) > 0 {
		b.WriteString("\nNo longer reported:\n")
		for _, it := range removed {
			fmt.Fprintf(&b, "  • %s\n", it.Title)
		}
	}
	if !s.HideSource && click != "" {
		fmt.Fprintf(&b, "\n%s\n", click)
	}

	title := "📦 " + label
	if len(added) > 0 {
		short := added[0].Body
		if short == "" {
			short = added[0].Title
		}
		if len(short) > 80 {
			short = short[:80] + "…"
		}
		title = fmt.Sprintf("📦 %s: %s", label, short)
	}

	return Notification{
		Title:    title,
		Body:     b.String(),
		Priority: priority,
		Tags:     "package",
		Click:    click,
	}
}
