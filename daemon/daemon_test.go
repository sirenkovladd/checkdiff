package daemon

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"checkdiff/config"
	"checkdiff/notify"
	"checkdiff/schedule"
	"checkdiff/source"
	"checkdiff/state"
)

func TestDaemonStartStop(t *testing.T) {
	// Use a very short interval so the ticker would fire during
	// the test if we didn't stop the daemon promptly. The URL
	// points at 127.0.0.1:1 (port 1 is reserved/unused) so the
	// initial check fails fast with a connection error — which
	// is what we want, since the test is about the goroutine
	// lifecycle, not fetch success.
	enabled := true
	cfg := &config.Config{
		Check: config.CheckConfig{Interval: "100ms"},
		Sources: []source.Source{
			{
				ID:      "test",
				Name:    "test source",
				Type:    "json",
				URL:     "https://127.0.0.1:1",
				Enabled: &enabled,
			},
		},
	}
	st := &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}
	ntfy := notify.New("https://ntfy.sh", "test")

	d := NewDaemon(cfg, st, ntfy, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d.Start(ctx)
	// Immediately stop. The initial check goroutine will fail
	// with a connection error (logged, not asserted), then the
	// ticker loop will see the cancelled context and exit.
	d.Stop()

	d.mu.Lock()
	runners := len(d.runners)
	d.mu.Unlock()
	if runners != 0 {
		t.Errorf("after Stop: got %d runners, want 0", runners)
	}
}

func TestDaemonSkipsDisabledSources(t *testing.T) {
	disabled := false
	cfg := &config.Config{
		Check: config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{
			{
				ID:      "disabled",
				Name:    "disabled source",
				Type:    "json",
				URL:     "https://127.0.0.1:1",
				Enabled: &disabled,
			},
		},
	}
	st := &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}
	ntfy := notify.New("https://ntfy.sh", "test")

	d := NewDaemon(cfg, st, ntfy, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d.Start(ctx)
	defer d.Stop()

	d.mu.Lock()
	runners := len(d.runners)
	d.mu.Unlock()
	if runners != 0 {
		t.Errorf("disabled source should not start a runner, got %d runners", runners)
	}
}

func TestDaemonEnabledDefaultsTrue(t *testing.T) {
	// A source with no Enabled field (nil pointer) should be
	// treated as enabled — this preserves backward
	// compatibility with configs written before the Enabled
	// field existed.
	cfg := &config.Config{
		Check: config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{
			{
				ID:      "no-flag",
				Name:    "no enabled flag",
				Type:    "json",
				URL:     "https://127.0.0.1:1",
				Enabled: nil,
			},
		},
	}
	st := &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}
	ntfy := notify.New("https://ntfy.sh", "test")

	d := NewDaemon(cfg, st, ntfy, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d.Start(ctx)
	defer d.Stop()

	d.mu.Lock()
	runners := len(d.runners)
	d.mu.Unlock()
	if runners != 1 {
		t.Errorf("source with nil Enabled should be treated as enabled, got %d runners", runners)
	}
}

func TestSourceIsEnabled(t *testing.T) {
	yes := true
	no := false
	cases := []struct {
		name string
		ptr  *bool
		want bool
	}{
		{"nil defaults to true", nil, true},
		{"explicit true", &yes, true},
		{"explicit false", &no, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &source.Source{Enabled: c.ptr}
			if got := s.IsEnabled(); got != c.want {
				t.Errorf("IsEnabled() = %v, want %v", got, c.want)
			}
		})
	}
}

func TestSourceSetEnabled(t *testing.T) {
	s := &source.Source{}
	if !s.IsEnabled() {
		t.Errorf("new Source should default to enabled")
	}
	s.SetEnabled(false)
	if s.IsEnabled() {
		t.Errorf("SetEnabled(false) did not take effect")
	}
	s.SetEnabled(true)
	if !s.IsEnabled() {
		t.Errorf("SetEnabled(true) did not take effect")
	}
}

// TestDaemonStopIsIdempotent guards against a regression where
// calling Stop twice would deadlock on the second call (because
// the runners map is cleared after the first wait).
func TestDaemonStopIsIdempotent(t *testing.T) {
	cfg := &config.Config{
		Check: config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{
			{ID: "x", Name: "x", Type: "json", URL: "https://127.0.0.1:1"},
		},
	}
	st := &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}
	ntfy := notify.New("https://ntfy.sh", "test")

	d := NewDaemon(cfg, st, ntfy, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	d.Start(ctx)
	d.Stop()
	// Second Stop should not deadlock.
	done := make(chan struct{})
	go func() {
		d.Stop()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Errorf("second Stop did not return within 2s (likely deadlocked)")
	}
}

func TestDaemonTriggerNowUnknown(t *testing.T) {
	cfg := &config.Config{
		Check:   config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{},
	}
	d := NewDaemon(cfg, &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}, notify.New("https://ntfy.sh", "test"), false)
	if err := d.TriggerNow("nope"); err == nil {
		t.Errorf("TriggerNow on unknown source: got nil error, want error")
	}
}

func TestDaemonTriggerNowKnown(t *testing.T) {
	// TriggerNow on a known source must return immediately
	// (not block on the check completing). The check itself
	// runs in the goroutine and will fail with a connection
	// error since 127.0.0.1:1 is unused — that's fine, the
	// test is about the non-blocking send to runNowCh.
	enabled := true
	cfg := &config.Config{
		Check: config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{
			{ID: "x", Name: "x", Type: "json", URL: "https://127.0.0.1:1", Enabled: &enabled},
		},
	}
	d := NewDaemon(cfg, &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}, notify.New("https://ntfy.sh", "test"), false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	defer d.Stop()

	done := make(chan error, 1)
	go func() { done <- d.TriggerNow("x") }()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("TriggerNow on known source: got %v, want nil", err)
		}
	case <-time.After(time.Second):
		t.Errorf("TriggerNow did not return within 1s (likely blocked)")
	}
}

func TestDaemonTriggerNowIsIdempotent(t *testing.T) {
	// A second TriggerNow while the first is in flight must not
	// block: the runNowCh channel is buffered to size 1, so the
	// second send is silently dropped.
	enabled := true
	cfg := &config.Config{
		Check: config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{
			{ID: "x", Name: "x", Type: "json", URL: "https://127.0.0.1:1", Enabled: &enabled},
		},
	}
	d := NewDaemon(cfg, &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}, notify.New("https://ntfy.sh", "test"), false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	defer d.Stop()

	// Two rapid triggers. Both must return immediately.
	done := make(chan struct{}, 2)
	go func() { _ = d.TriggerNow("x"); done <- struct{}{} }()
	go func() { _ = d.TriggerNow("x"); done <- struct{}{} }()
	for i := 0; i < 2; i++ {
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Errorf("TriggerNow #%d did not return within 1s (likely blocked)", i+1)
		}
	}
}

func TestDaemonReloadUpdatesNtfyClient(t *testing.T) {
	// Reload with a new config that has a different ntfy topic
	// should update the daemon's existing ntfy client in place
	// (via notify.Client.Update), so the next notification
	// uses the new topic.
	enabled := true
	cfg := &config.Config{
		Ntfy:  config.NtfyConfig{Server: "https://ntfy.sh", Topic: "old"},
		Check: config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{
			{ID: "a", Name: "a", Type: "json", URL: "https://127.0.0.1:1", Enabled: &enabled},
		},
	}
	st := &state.State{Version: state.CurrentVersion, Sources: map[string]*state.SourceState{}}
	ntfy := notify.New("https://ntfy.sh", "old")
	d := NewDaemon(cfg, st, ntfy, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	defer d.Stop()

	if d.ntfy.Topic() != "old" {
		t.Fatalf("initial ntfy.Topic = %q, want old", d.ntfy.Topic())
	}

	newCfg := *cfg
	newCfg.Ntfy.Topic = "new"
	d.Reload(&newCfg)
	if d.ntfy.Topic() != "new" {
		t.Errorf("after Reload: ntfy.Topic = %q, want new", d.ntfy.Topic())
	}
}

func TestDaemonReloadSwapsConfig(t *testing.T) {
	// Reload with a new config should replace the runner for
	// an existing source and add a runner for a new one.
	enabled := true
	cfg := &config.Config{
		Check: config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{
			{ID: "a", Name: "a", Type: "json", URL: "https://127.0.0.1:1", Enabled: &enabled},
		},
	}
	st := &state.State{Version: state.CurrentVersion, Sources: map[string]*state.SourceState{}}
	d := NewDaemon(cfg, st, notify.New("https://ntfy.sh", "test"), false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	defer d.Stop()

	// Build a new config: a is still here (unchanged), b is new.
	newCfg := &config.Config{
		Check: config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{
			{ID: "a", Name: "a", Type: "json", URL: "https://127.0.0.1:1", Enabled: &enabled},
			{ID: "b", Name: "b", Type: "json", URL: "https://127.0.0.1:1", Enabled: &enabled},
		},
	}
	d.Reload(newCfg)

	d.mu.Lock()
	runners := len(d.runners)
	d.mu.Unlock()
	if runners != 2 {
		t.Errorf("after Reload: got %d runners, want 2", runners)
	}
}

func TestDaemonReloadRemovesSource(t *testing.T) {
	// Reload with a config that drops a source should cancel
	// that source's runner.
	enabled := true
	cfg := &config.Config{
		Check: config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{
			{ID: "a", Name: "a", Type: "json", URL: "https://127.0.0.1:1", Enabled: &enabled},
			{ID: "b", Name: "b", Type: "json", URL: "https://127.0.0.1:1", Enabled: &enabled},
		},
	}
	st := &state.State{Version: state.CurrentVersion, Sources: map[string]*state.SourceState{}}
	d := NewDaemon(cfg, st, notify.New("https://ntfy.sh", "test"), false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	defer d.Stop()

	// New config: only a remains.
	newCfg := &config.Config{
		Check: config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{
			{ID: "a", Name: "a", Type: "json", URL: "https://127.0.0.1:1", Enabled: &enabled},
		},
	}
	d.Reload(newCfg)

	d.mu.Lock()
	runners := len(d.runners)
	_, hasB := d.runners["b"]
	d.mu.Unlock()
	if runners != 1 {
		t.Errorf("after Reload: got %d runners, want 1", runners)
	}
	if hasB {
		t.Errorf("source b should have been removed by Reload")
	}
}

func TestDaemonReloadBeforeStartIsNoOp(t *testing.T) {
	// Reload before Start should be a safe no-op (parentCtx is
	// nil).
	cfg := &config.Config{
		Check:   config.CheckConfig{Interval: "1h"},
		Sources: []source.Source{},
	}
	d := NewDaemon(cfg, &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}, notify.New("https://ntfy.sh", "test"), false)
	// Must not panic.
	d.Reload(cfg)
}

// errorNtfyStub spins up an httptest server that records error
// notification publishes (path, Title, Priority, Tags headers).
// It returns the client pointed at the stub plus pointers to the
// recorded values for assertions.
func errorNtfyStub(t *testing.T, defaultTopic string) (*notify.Client, *int32, *string, *string, *string, *string) {
	t.Helper()
	var hits int32
	var lastPath, lastTitle, lastPriority, lastTags string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		lastPath = r.URL.Path
		lastTitle = r.Header.Get("Title")
		lastPriority = r.Header.Get("Priority")
		lastTags = r.Header.Get("Tags")
		w.WriteHeader(200)
	}))
	t.Cleanup(srv.Close)
	return notify.New(srv.URL, defaultTopic), &hits, &lastPath, &lastTitle, &lastPriority, &lastTags
}

func TestDaemonRunOnceNotifiesOnFetchError(t *testing.T) {
	// An unsupported source type makes source.Fetch fail
	// immediately (no network). runOnce must publish one
	// high-priority warning and record the error in state
	// without touching items_seen.
	ntfy, hits, _, lastTitle, lastPriority, lastTags := errorNtfyStub(t, "default-topic")
	st := &state.State{Version: state.CurrentVersion, Sources: map[string]*state.SourceState{}}
	cfg := &config.Config{Check: config.CheckConfig{Interval: "1h"}}
	d := NewDaemon(cfg, st, ntfy, false)
	s := &source.Source{ID: "bad", Name: "bad source", Type: "nope", URL: "https://example.com"}
	next, err := schedule.Parse("1h")
	if err != nil {
		t.Fatalf("schedule.Parse: %v", err)
	}
	d.runOnce(context.Background(), s, &sourceRunner{runNowCh: make(chan struct{}, 1)}, next)
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Fatalf("publish hits = %d, want 1 (fetch error must notify)", got)
	}
	if !strings.Contains(*lastTitle, "check failed") {
		t.Errorf("Title = %q, want it to contain %q", *lastTitle, "check failed")
	}
	if *lastPriority != "high" {
		t.Errorf("Priority = %q, want high", *lastPriority)
	}
	if *lastTags != "warning" {
		t.Errorf("Tags = %q, want warning", *lastTags)
	}
	ss := st.Snapshot("bad")
	if ss == nil || ss.Record == nil || ss.Record.LastError == "" {
		t.Errorf("state should record last_error after fetch failure, got %+v", ss)
	}
}

func TestDaemonRunOnceSuppressesRepeatError(t *testing.T) {
	// The same error re-firing must NOT notify again (dedup):
	// two consecutive identical failures produce one notification.
	// The second run still records state but stays quiet so ntfy
	// isn't spammed every tick.
	ntfy, hits, _, _, _, _ := errorNtfyStub(t, "default-topic")
	st := &state.State{Version: state.CurrentVersion, Sources: map[string]*state.SourceState{}}
	cfg := &config.Config{Check: config.CheckConfig{Interval: "1h"}}
	d := NewDaemon(cfg, st, ntfy, false)
	s := &source.Source{ID: "bad", Name: "bad source", Type: "nope", URL: "https://example.com"}
	next, _ := schedule.Parse("1h")
	r := &sourceRunner{runNowCh: make(chan struct{}, 1)}
	d.runOnce(context.Background(), s, r, next)
	d.runOnce(context.Background(), s, r, next)
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Errorf("publish hits = %d, want 1 (repeat error must be suppressed)", got)
	}
}

func TestDaemonRunOnceNotifiesOnChangedError(t *testing.T) {
	// A different error message is new information: it must
	// notify again even though the previous tick also failed.
	ntfy, hits, _, _, _, _ := errorNtfyStub(t, "default-topic")
	st := &state.State{Version: state.CurrentVersion, Sources: map[string]*state.SourceState{}}
	cfg := &config.Config{Check: config.CheckConfig{Interval: "1h"}}
	d := NewDaemon(cfg, st, ntfy, false)
	s := &source.Source{ID: "bad", Name: "bad source", Type: "nope", URL: "https://example.com"}
	next, _ := schedule.Parse("1h")
	r := &sourceRunner{runNowCh: make(chan struct{}, 1)}
	d.runOnce(context.Background(), s, r, next)
	// Simulate the error changing (e.g. DNS error becomes HTTP
	// 500) by rewriting the stored message, then fail again.
	if ss := st.Snapshot("bad"); ss == nil || ss.Record == nil || ss.Record.LastError == "" {
		t.Fatalf("expected recorded error after first failure, got %+v", ss)
	}
	st.RecordError("bad", time.Now(), time.Now().Add(time.Hour), errors.New("injected different failure"))
	d.runOnce(context.Background(), s, r, next)
	if got := atomic.LoadInt32(hits); got != 2 {
		t.Errorf("publish hits = %d, want 2 (changed error must notify again)", got)
	}
}

func TestDaemonRunOnceNotifiesAfterRecovery(t *testing.T) {
	// Success clears LastError, so the same error re-firing
	// after a recovery is new again and must notify.
	ntfy, hits, _, _, _, _ := errorNtfyStub(t, "default-topic")
	st := &state.State{Version: state.CurrentVersion, Sources: map[string]*state.SourceState{}}
	cfg := &config.Config{Check: config.CheckConfig{Interval: "1h"}}
	d := NewDaemon(cfg, st, ntfy, false)
	s := &source.Source{ID: "bad", Name: "bad source", Type: "nope", URL: "https://example.com"}
	next, _ := schedule.Parse("1h")
	r := &sourceRunner{runNowCh: make(chan struct{}, 1)}
	d.runOnce(context.Background(), s, r, next)
	// Simulate a successful check clearing the error.
	st.Remember("bad", nil, time.Now(), time.Now().Add(time.Hour), 0, 0, "")
	d.runOnce(context.Background(), s, r, next)
	if got := atomic.LoadInt32(hits); got != 2 {
		t.Errorf("publish hits = %d, want 2 (error after recovery must notify again)", got)
	}
}

func TestDaemonErrorNotifyRespectsPerSourceTopic(t *testing.T) {
	// A source with its own topic must publish the error
	// warning there, not on the client's default topic.
	ntfy, hits, lastPath, _, _, _ := errorNtfyStub(t, "default-topic")
	st := &state.State{Version: state.CurrentVersion, Sources: map[string]*state.SourceState{}}
	cfg := &config.Config{Check: config.CheckConfig{Interval: "1h"}}
	d := NewDaemon(cfg, st, ntfy, false)
	s := &source.Source{ID: "bad", Name: "bad source", Type: "nope", URL: "https://example.com", Topic: "my-channel"}
	next, _ := schedule.Parse("1h")
	d.runOnce(context.Background(), s, &sourceRunner{runNowCh: make(chan struct{}, 1)}, next)
	if got := atomic.LoadInt32(hits); got != 1 {
		t.Fatalf("publish hits = %d, want 1", got)
	}
	if *lastPath != "/my-channel" {
		t.Errorf("published path = %q, want /my-channel", *lastPath)
	}
}
