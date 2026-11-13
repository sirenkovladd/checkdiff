package webapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"checkdiff/config"
	"checkdiff/daemon"
	"checkdiff/notify"
	"checkdiff/source"
	"checkdiff/state"
)

// newTestWebServer builds a Server wired to a minimal
// in-memory daemon and state. The returned server is not
// started; tests use the underlying handler directly via
// httptest.
func newTestWebServer(t *testing.T, token string) *Server {
	t.Helper()
	var tok *string
	if token != "" {
		tok = &token
	}
	cfg := &config.Config{
		Ntfy:  config.NtfyConfig{Topic: "test"},
		Check: config.CheckConfig{Interval: "1h"},
		Web:   config.WebConfig{Listen: "127.0.0.1:0", Token: tok},
		Sources: []source.Source{
			{ID: "alpha", Name: "alpha", Type: "json", URL: "https://example.com/a"},
			{ID: "beta", Name: "beta", Type: "html", URL: "https://example.com/b"},
		},
	}
	d := daemon.NewDaemon(cfg, &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}, notify.New("https://ntfy.sh", "test"), false)
	st := &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{
			"alpha": {
				Baseline: &state.Baseline{ItemsSeen: map[string]bool{"x": true}, ItemsCount: 1},
				Record:   &state.Record{},
			},
		},
	}
	dir := t.TempDir()
	return NewServer(cfg, d, st, dir+"/config.toml", dir+"/state.json")
}

// callAuth is a test helper that hits a path on the
// top-level mux with the given token (empty string means no
// auth). It registers routes on a fresh mux each call;
// concurrent callAuth invocations therefore use independent
// muxes, but the underlying Server's mu serializes the
// in-memory config mutations.
func callAuth(ws *Server, method, path, token, body string) *httptest.ResponseRecorder {
	handler := ws.RegisterForTest()

	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)
	return rw
}

// The "ws_..." helpers peek into the Server's state via the
// methods it exposes. They are used here so we can share the
// same config / state across multiple auth checks without
// rebuilding from scratch.
func ws_cfg(ws *Server) *config.Config    { return ws.ConfigForTest() }
func ws_daemon(ws *Server) *daemon.Daemon { return ws.DaemonForTest() }
func ws_state(ws *Server) *state.State    { return ws.StateForTest() }
func ws_configPath(ws *Server) string     { return ws.ConfigPathForTest() }
func ws_statePath(ws *Server) string      { return ws.StatePathForTest() }

func TestWebAuthRequiresToken(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	rw := callAuth(ws, "GET", "/api/state", "", "")
	if rw.Code != http.StatusUnauthorized {
		t.Errorf("no token: got %d, want 401", rw.Code)
	}
}

func TestWebAuthRejectsWrongToken(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	rw := callAuth(ws, "GET", "/api/state", "wrong", "")
	if rw.Code != http.StatusUnauthorized {
		t.Errorf("wrong token: got %d, want 401", rw.Code)
	}
}

func TestWebAuthAcceptsHeaderToken(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	rw := callAuth(ws, "GET", "/api/state", "secret123", "")
	if rw.Code != http.StatusOK {
		t.Errorf("right token via header: got %d, want 200", rw.Code)
	}
}

func TestWebAuthAcceptsQueryToken(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	probe := NewServer(ws_cfg(ws), ws_daemon(ws), ws_state(ws), ws_configPath(ws), ws_statePath(ws))
	probe.Reload(ws_cfg(ws))
	handler := probe.RegisterForTest()
	req := httptest.NewRequest("GET", "/api/state?token=secret123", nil)
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)
	if rw.Code != http.StatusOK {
		t.Errorf("right token via query: got %d, want 200", rw.Code)
	}
}

func TestWebAuthMissingBearerPrefix(t *testing.T) {
	// A bare token in the Authorization header (no "Bearer "
	// prefix) must be rejected. Otherwise an attacker who can
	// set a header to a known prefix could bypass the bearer
	// semantics.
	ws := newTestWebServer(t, "secret123")
	probe := NewServer(ws_cfg(ws), ws_daemon(ws), ws_state(ws), ws_configPath(ws), ws_statePath(ws))
	probe.Reload(ws_cfg(ws))
	handler := probe.RegisterForTest()
	req := httptest.NewRequest("GET", "/api/state", nil)
	req.Header.Set("Authorization", "secret123")
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)
	if rw.Code != http.StatusUnauthorized {
		t.Errorf("missing Bearer prefix: got %d, want 401", rw.Code)
	}
}

func TestWebStateEndpoint(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	rw := callAuth(ws, "GET", "/api/state", "secret123", "")
	if rw.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rw.Code)
	}
	var got map[string]*state.SourceState
	if err := json.NewDecoder(rw.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := got["alpha"]; !ok {
		t.Errorf("state response missing 'alpha' source")
	}
}

func TestWebConfigEndpointMasksToken(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	rw := callAuth(ws, "GET", "/api/config", "secret123", "")
	if rw.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rw.Code)
	}
	var got config.Config
	if err := json.NewDecoder(rw.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Web.Token == nil || *got.Web.Token != "****" {
		t.Errorf("Web.Token = %v, want pointer to \"****\" (must be masked in /api/config response)", got.Web.Token)
	}
}

func TestWebOverviewEndpoint(t *testing.T) {
	// /api/overview bundles the three pieces of data the web
	// UI polls on every refresh into a single response:
	// the source list, the per-source runtime state, and the
	// (token-masked) config. All three must be present and
	// well-formed.
	ws := newTestWebServer(t, "secret123")
	rw := callAuth(ws, "GET", "/api/overview", "secret123", "")
	if rw.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rw.Code)
	}
	var got struct {
		Sources []source.Source               `json:"sources"`
		State   map[string]*state.SourceState `json:"state"`
		Config  config.Config                 `json:"config"`
	}
	if err := json.NewDecoder(rw.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Sources) != 2 {
		t.Errorf("sources: got %d, want 2", len(got.Sources))
	}
	if _, ok := got.State["alpha"]; !ok {
		t.Errorf("state missing 'alpha'")
	}
	if got.Config.Ntfy.Topic != "test" {
		t.Errorf("config.ntfy.topic = %q, want test", got.Config.Ntfy.Topic)
	}
	// Token must be masked, same as /api/config.
	if got.Config.Web.Token == nil || *got.Config.Web.Token != "****" {
		t.Errorf("config.web.token = %v, want pointer to \"****\" (must be masked)", got.Config.Web.Token)
	}
}

func TestWebOverviewRequiresAuth(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	rw := callAuth(ws, "GET", "/api/overview", "", "")
	if rw.Code != http.StatusUnauthorized {
		t.Errorf("no token: got %d, want 401", rw.Code)
	}
}

func TestWebSourcesGET(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	rw := callAuth(ws, "GET", "/api/sources", "secret123", "")
	if rw.Code != http.StatusOK {
		t.Fatalf("got %d, want 200", rw.Code)
	}
	var got []source.Source
	if err := json.NewDecoder(rw.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 2 {
		t.Errorf("got %d sources, want 2", len(got))
	}
}

func TestWebSourcesPOST(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	body := `{"id":"gamma","name":"gamma","type":"json","url":"https://example.com/g","topic":"gamma-chan"}`
	rw := callAuth(ws, "POST", "/api/sources", "secret123", body)
	if rw.Code != http.StatusCreated {
		t.Errorf("POST: got %d, want 201", rw.Code)
	}
	cfg := ws_cfg(ws)
	if got := len(cfg.Sources); got != 3 {
		t.Errorf("after POST: got %d sources, want 3", got)
	}
	if cfg.Sources[2].ID != "gamma" {
		t.Errorf("appended source ID = %q, want gamma", cfg.Sources[2].ID)
	}
	if cfg.Sources[2].Topic != "gamma-chan" {
		t.Errorf("appended source topic = %q, want gamma-chan", cfg.Sources[2].Topic)
	}
}

func TestWebSourcePUT(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	body := `{"id":"alpha","name":"renamed","type":"json","url":"https://example.com/a2"}`
	rw := callAuth(ws, "PUT", "/api/sources/alpha", "secret123", body)
	if rw.Code != http.StatusOK {
		t.Errorf("PUT: got %d, want 200", rw.Code)
	}
	for _, s := range ws_cfg(ws).Sources {
		if s.ID == "alpha" && s.Name != "renamed" {
			t.Errorf("PUT did not update: alpha.Name = %q, want renamed", s.Name)
		}
	}
}

func TestWebSourceDELETE(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	rw := callAuth(ws, "DELETE", "/api/sources/alpha", "secret123", "")
	if rw.Code != http.StatusNoContent {
		t.Errorf("DELETE: got %d, want 204", rw.Code)
	}
	if got := len(ws_cfg(ws).Sources); got != 1 {
		t.Errorf("after DELETE: got %d sources, want 1", got)
	}
	for _, s := range ws_cfg(ws).Sources {
		if s.ID == "alpha" {
			t.Errorf("alpha should have been removed")
		}
	}
}

func TestWebStartNoOpsWhenTokenEmpty(t *testing.T) {
	// With an empty token, Start() must not bind a port. The
	// daemon still runs; only the HTTP surface is disabled.
	ws := newTestWebServer(t, "")
	if err := ws.Start(); err != nil {
		t.Errorf("Start with empty token: got %v, want nil", err)
	}
	ws.Stop() // should also be safe
}

func TestWebSettingsPUT(t *testing.T) {
	// PUT /api/settings updates the ntfy/check/web blocks and
	// persists the config to disk. Reload picks up the change
	// via the fsnotify watcher; in this unit test we just
	// verify the in-memory and on-disk state.
	ws := newTestWebServer(t, "oldtoken")
	body := `{"ntfy":{"server":"https://ntfy.example.com","topic":"newtopic"},"web":{"token":"newtoken","listen":"127.0.0.1:9090"},"check":{"interval":"30m"}}`
	rw := callAuth(ws, "PUT", "/api/settings", "oldtoken", body)
	if rw.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings: got %d, want 200; body=%s", rw.Code, rw.Body.String())
	}
	cfg := ws_cfg(ws)
	if cfg.Ntfy.Server != "https://ntfy.example.com" {
		t.Errorf("Ntfy.Server = %q, want example.com", cfg.Ntfy.Server)
	}
	if cfg.Ntfy.Topic != "newtopic" {
		t.Errorf("Ntfy.Topic = %q, want newtopic", cfg.Ntfy.Topic)
	}
	if cfg.Check.Interval != "30m" {
		t.Errorf("Check.Interval = %q, want 30m", cfg.Check.Interval)
	}
	if cfg.Web.Listen != "127.0.0.1:9090" {
		t.Errorf("Web.Listen = %q, want 127.0.0.1:9090", cfg.Web.Listen)
	}
	// Token in the response is masked.
	var resp config.Config
	if err := json.Unmarshal(rw.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Web.Token == nil || *resp.Web.Token != "****" {
		t.Errorf("response Web.Token = %v, want masked \"****\"", resp.Web.Token)
	}
	// On-disk config reflects the change too.
	diskCfg, err := config.Load(ws_configPath(ws))
	if err != nil {
		t.Fatalf("config.Load after PUT: %v", err)
	}
	if diskCfg.Ntfy.Topic != "newtopic" {
		t.Errorf("on-disk Ntfy.Topic = %q, want newtopic", diskCfg.Ntfy.Topic)
	}
}

// TestWebSettingsPreservesTokenWhenAbsent is the regression
// test for the silent-token-clear bug: saving the Settings
// form with the token field left blank must NOT wipe the
// existing token. The web UI's settings form omits the
// "token" key from the JSON when the user didn't type one,
// and the server must treat "absent" as "leave alone" rather
// than as "set to empty string". With Token typed as
// *string, the absent case is nil and is correctly skipped.
func TestWebSettingsPreservesTokenWhenAbsent(t *testing.T) {
	ws := newTestWebServer(t, "secret-keep-me")

	// Mirror the exact JSON the web UI sends when the user
	// only changed the default interval: web block has
	// listen, no token key.
	body := `{"ntfy":{"server":"https://ntfy.sh","topic":"vUYg5Qa3YqFkb8SE"},"check":{"interval":"10m"},"web":{"listen":"127.0.0.1:8765"}}`
	rw := callAuth(ws, "PUT", "/api/settings", "secret-keep-me", body)
	if rw.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings: got %d, want 200; body=%s", rw.Code, rw.Body.String())
	}

	// In-memory token must be unchanged.
	cfg := ws_cfg(ws)
	if cfg.Web.Token == nil || *cfg.Web.Token != "secret-keep-me" {
		t.Errorf("in-memory Web.Token = %v, want pointer to \"secret-keep-me\"", cfg.Web.Token)
	}

	// On-disk token must be unchanged.
	disk, err := config.Load(ws_configPath(ws))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if disk.Web.Token == nil || *disk.Web.Token != "secret-keep-me" {
		t.Errorf("on-disk Web.Token = %v, want pointer to \"secret-keep-me\"", disk.Web.Token)
	}

	// Auth with the original token still works (proves the
	// server hasn't been disabled by the save).
	rw2 := callAuth(ws, "GET", "/api/state", "secret-keep-me", "")
	if rw2.Code != http.StatusOK {
		t.Errorf("auth with original token after PUT: got %d, want 200", rw2.Code)
	}
}

// TestWebSettingsExplicitEmptyTokenDisablesWeb documents the
// supported way to disable the web UI from the API: send an
// explicit empty string for token. This is the legitimate
// "field present, value is empty" case the *string change
// preserves (in contrast to TestWebSettingsPreservesTokenWhenAbsent,
// which covers the "field absent" case).
func TestWebSettingsExplicitEmptyTokenDisablesWeb(t *testing.T) {
	ws := newTestWebServer(t, "token-to-clear")

	// Empty string for token: web UI will be disabled on the
	// next reload.
	body := `{"web":{"token":""}}`
	rw := callAuth(ws, "PUT", "/api/settings", "token-to-clear", body)
	if rw.Code != http.StatusOK {
		t.Fatalf("PUT /api/settings: got %d, want 200; body=%s", rw.Code, rw.Body.String())
	}
	cfg := ws_cfg(ws)
	if cfg.Web.Token == nil || *cfg.Web.Token != "" {
		t.Errorf("in-memory Web.Token = %v, want pointer to \"\" (explicit clear)", cfg.Web.Token)
	}
	disk, err := config.Load(ws_configPath(ws))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	// On disk the token is empty (either nil or &"" depending
	// on the encoder's omitempty semantics for *string;
	// pointer-empty values are still emitted as token = ""
	// because omitempty on a pointer tests the pointer, not
	// the value). Both forms round-trip to the same effect
	// at runtime: empty token → web UI disabled.
	if disk.Web.Token != nil && *disk.Web.Token != "" {
		t.Errorf("on-disk Web.Token = %v, want empty (nil or pointer to \"\")", *disk.Web.Token)
	}
}

func TestWebRotateToken(t *testing.T) {
	ws := newTestWebServer(t, "oldtoken")
	rw := callAuth(ws, "POST", "/api/rotate-token", "oldtoken", "")
	if rw.Code != http.StatusOK {
		t.Fatalf("rotate: got %d, want 200; body=%s", rw.Code, rw.Body.String())
	}
	var resp struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(rw.Body).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Token == "" {
		t.Errorf("rotate: response token is empty")
	}
	if resp.Token == "oldtoken" {
		t.Errorf("rotate: token did not change")
	}
	cfg := ws_cfg(ws)
	if cfg.Web.Token == nil || *cfg.Web.Token != resp.Token {
		t.Errorf("in-memory token = %v, want pointer to %q", cfg.Web.Token, resp.Token)
	}
	rw2 := callAuth(ws, "GET", "/api/state", "oldtoken", "")
	if rw2.Code != http.StatusUnauthorized {
		t.Errorf("old token after rotate: got %d, want 401", rw2.Code)
	}
	rw3 := callAuth(ws, "GET", "/api/state", resp.Token, "")
	if rw3.Code != http.StatusOK {
		t.Errorf("new token after rotate: got %d, want 200", rw3.Code)
	}
	disk, err := config.Load(ws_configPath(ws))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if disk.Web.Token == nil || *disk.Web.Token != resp.Token {
		t.Errorf("on-disk token = %v, want pointer to %q", disk.Web.Token, resp.Token)
	}
}

func TestWebSettingsRejectsBadInterval(t *testing.T) {
	ws := newTestWebServer(t, "secret")
	body := `{"check":{"interval":"not-a-duration"}}`
	rw := callAuth(ws, "PUT", "/api/settings", "secret", body)
	if rw.Code != http.StatusBadRequest {
		t.Errorf("bad interval: got %d, want 400", rw.Code)
	}
}

func TestWebSourcesPOSTPersistsToDisk(t *testing.T) {
	ws := newTestWebServer(t, "secret")
	body := `{"id":"gamma","name":"gamma","type":"json","url":"https://example.com/g"}`
	rw := callAuth(ws, "POST", "/api/sources", "secret", body)
	if rw.Code != http.StatusCreated {
		t.Fatalf("POST: got %d, want 201; body=%s", rw.Code, rw.Body.String())
	}
	diskCfg, err := config.Load(ws_configPath(ws))
	if err != nil {
		t.Fatalf("config.Load after POST: %v", err)
	}
	found := false
	for _, s := range diskCfg.Sources {
		if s.ID == "gamma" {
			found = true
		}
	}
	if !found {
		t.Errorf("POST did not persist to disk; on-disk sources: %+v", diskCfg.Sources)
	}
}

func TestWebSourcePUTPersistsToDisk(t *testing.T) {
	ws := newTestWebServer(t, "secret")
	body := `{"id":"alpha","name":"renamed","type":"json","url":"https://example.com/a2"}`
	rw := callAuth(ws, "PUT", "/api/sources/alpha", "secret", body)
	if rw.Code != http.StatusOK {
		t.Fatalf("PUT: got %d, want 200", rw.Code)
	}
	diskCfg, err := config.Load(ws_configPath(ws))
	if err != nil {
		t.Fatalf("config.Load after PUT: %v", err)
	}
	for _, s := range diskCfg.Sources {
		if s.ID == "alpha" && s.Name != "renamed" {
			t.Errorf("PUT did not persist; on-disk alpha.Name = %q, want renamed", s.Name)
		}
	}
}

func TestWebSourceDELETEPersistsToDisk(t *testing.T) {
	ws := newTestWebServer(t, "secret")
	rw := callAuth(ws, "DELETE", "/api/sources/alpha", "secret", "")
	if rw.Code != http.StatusNoContent {
		t.Fatalf("DELETE: got %d, want 204", rw.Code)
	}
	diskCfg, err := config.Load(ws_configPath(ws))
	if err != nil {
		t.Fatalf("config.Load after DELETE: %v", err)
	}
	for _, s := range diskCfg.Sources {
		if s.ID == "alpha" {
			t.Errorf("DELETE did not persist; alpha still on disk")
		}
	}
}

func TestWebSourcesPOSTRejectsDuplicate(t *testing.T) {
	ws := newTestWebServer(t, "secret")
	body := `{"id":"alpha","name":"dup","type":"json","url":"https://example.com/x"}`
	rw := callAuth(ws, "POST", "/api/sources", "secret", body)
	if rw.Code != http.StatusBadRequest {
		t.Errorf("duplicate id: got %d, want 400", rw.Code)
	}
}

func TestWebSourcesPOSTRejectsInvalid(t *testing.T) {
	ws := newTestWebServer(t, "secret")
	body := `{"id":"bad","name":"bad","type":"json"}`
	rw := callAuth(ws, "POST", "/api/sources", "secret", body)
	if rw.Code != http.StatusBadRequest {
		t.Errorf("invalid source: got %d, want 400", rw.Code)
	}
}

func TestWebSourcesConcurrentWrites(t *testing.T) {
	// Multiple concurrent POSTs must not panic and must not
	// lose any source. Without the writeMu serialization, two
	// handlers appending to the same slice can race and one
	// will overwrite the other's addition; or an out-of-range
	// slice operation in a rollback can panic.
	ws := newTestWebServer(t, "secret")
	const n = 20
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := fmt.Sprintf(`{"id":"src-%d","name":"src %d","type":"json","url":"https://example.com/%d"}`, i, i, i)
			rw := callAuth(ws, "POST", "/api/sources", "secret", body)
			if rw.Code != http.StatusCreated {
				errs <- fmt.Errorf("src-%d: got %d, want 201", i, rw.Code)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	diskCfg, err := config.Load(ws_configPath(ws))
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	if got := len(diskCfg.Sources); got != 2+n {
		t.Errorf("on-disk sources: got %d, want %d (2 initial + %d added)", got, 2+n, n)
	}
}

func TestWebSourceContentJsonValue(t *testing.T) {
	// The content endpoint for a json_value source should
	// return the current value as a string, plus the type
	// marker so the UI can branch on it.
	ws := newTestWebServer(t, "secret")
	handler := ws.RegisterForTest()
	// Seed the state's baseline for the source.
	ws_state(ws).Sources["alpha"] = &state.SourceState{
		Baseline: &state.Baseline{ItemsSeen: map[string]bool{"current value here": true}},
		Record:   &state.Record{},
	}
	// Update the source's type via the in-memory config.
	cfg := ws_cfg(ws)
	for i := range cfg.Sources {
		if cfg.Sources[i].ID == "alpha" {
			cfg.Sources[i].Type = "json_value"
			cfg.Sources[i].Path = "body.foo.bar"
			break
		}
	}
	req := httptest.NewRequest("GET", "/api/sources/alpha/content", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)
	if rw.Code != http.StatusOK {
		t.Fatalf("GET content: got %d, want 200; body=%s", rw.Code, rw.Body.String())
	}
	var got struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(rw.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Type != "json_value" {
		t.Errorf("type = %q, want json_value", got.Type)
	}
	if got.Value != "current value here" {
		t.Errorf("value = %q, want 'current value here'", got.Value)
	}
}

func TestWebSourceContentAmazon(t *testing.T) {
	// The content endpoint for an amazon source should
	// return the current status string as a single value
	// (matching the json_value shape) plus the type
	// marker so the UI can branch on it. The state stores
	// the formatted status string as the only item ID;
	// that's the value the user sees in the "View"
	// dialog.
	ws := newTestWebServer(t, "secret")
	handler := ws.RegisterForTest()
	// Seed the state's baseline for the source. The
	// amazon fetcher's Item ID is the formatted status
	// string ("Out for delivery; Step 3 of 4 (51%)"), so
	// that's what we put in ItemsSeen.
	ws_state(ws).Sources["alpha"] = &state.SourceState{
		Baseline: &state.Baseline{ItemsSeen: map[string]bool{"Out for delivery; Step 3 of 4 (51%)": true}},
		Record:   &state.Record{},
	}
	// Update the source's type and URL via the in-memory
	// config.
	cfg := ws_cfg(ws)
	for i := range cfg.Sources {
		if cfg.Sources[i].ID == "alpha" {
			cfg.Sources[i].Type = "amazon"
			cfg.Sources[i].URL = "https://www.amazon.ca/gp/your-account/ship-track?itemId=abc"
			break
		}
	}
	req := httptest.NewRequest("GET", "/api/sources/alpha/content", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)
	if rw.Code != http.StatusOK {
		t.Fatalf("GET content: got %d, want 200; body=%s", rw.Code, rw.Body.String())
	}
	var got struct {
		Type  string `json:"type"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(rw.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Type != "amazon" {
		t.Errorf("type = %q, want amazon", got.Type)
	}
	if got.Value != "Out for delivery; Step 3 of 4 (51%)" {
		t.Errorf("value = %q, want formatted status string", got.Value)
	}
}

func TestWebSourceContentJsonList(t *testing.T) {
	// For html/json sources, the content endpoint returns
	// the items currently in state.Baseline.ItemsSeen.
	// Items are sorted alphabetically for stable display.
	ws := newTestWebServer(t, "secret")
	handler := ws.RegisterForTest()
	// "alpha" is the json source in the test config. Seed
	// its baseline with two items and verify the response
	// surfaces both, sorted.
	ws_state(ws).Sources["alpha"] = &state.SourceState{
		Baseline: &state.Baseline{ItemsSeen: map[string]bool{
			"anthropic/claude-3.5-sonnet": true,
			"openai/gpt-4o":               true,
		}},
		Record: &state.Record{},
	}
	req := httptest.NewRequest("GET", "/api/sources/alpha/content", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)
	if rw.Code != http.StatusOK {
		t.Fatalf("GET content: got %d, want 200; body=%s", rw.Code, rw.Body.String())
	}
	var got struct {
		Type  string `json:"type"`
		Items []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"items"`
	}
	if err := json.NewDecoder(rw.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Type != "json" {
		t.Errorf("type = %q, want json", got.Type)
	}
	if len(got.Items) != 2 {
		t.Fatalf("items: got %d, want 2", len(got.Items))
	}
	// Items should be sorted alphabetically by id.
	if got.Items[0].ID != "anthropic/claude-3.5-sonnet" || got.Items[1].ID != "openai/gpt-4o" {
		t.Errorf("items not sorted: %+v", got.Items)
	}
}

func TestWebSourceContentUnknownSource(t *testing.T) {
	ws := newTestWebServer(t, "secret")
	handler := ws.RegisterForTest()
	req := httptest.NewRequest("GET", "/api/sources/no-such-source/content", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)
	if rw.Code != http.StatusNotFound {
		t.Errorf("unknown source: got %d, want 404", rw.Code)
	}
}

func TestWebSourceContentRequiresAuth(t *testing.T) {
	ws := newTestWebServer(t, "secret")
	handler := ws.RegisterForTest()
	req := httptest.NewRequest("GET", "/api/sources/alpha/content", nil)
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)
	if rw.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated: got %d, want 401", rw.Code)
	}
}

func TestTokenFromRequest(t *testing.T) {
	cases := []struct {
		name   string
		header string
		query  string
		want   string
	}{
		{"none", "", "", ""},
		{"bearer header", "Bearer abc123", "", "abc123"},
		{"bearer header with trailing space", "Bearer abc123 ", "", "abc123"},
		{"query takes over when no header", "", "xyz", "xyz"},
		{"header takes precedence over query", "Bearer header1", "query1", "header1"},
		{"header without bearer prefix is ignored", "abc123", "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/api/state", nil)
			if c.query != "" {
				q := r.URL.Query()
				q.Set("token", c.query)
				r.URL.RawQuery = q.Encode()
			}
			if c.header != "" {
				r.Header.Set("Authorization", c.header)
			}
			if got := TokenFromRequest(r); got != c.want {
				t.Errorf("TokenFromRequest = %q, want %q", got, c.want)
			}
		})
	}
}

func TestWebServesStaticAssets(t *testing.T) {
	ws := newTestWebServer(t, "secret123")
	probe := NewServer(ws_cfg(ws), ws_daemon(ws), ws_state(ws), ws_configPath(ws), ws_statePath(ws))
	probe.Reload(ws_cfg(ws))
	handler := probe.RegisterForTest()

	for _, path := range []string{"/", "/style.css", "/app.js"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest("GET", path, nil)
			req.Header.Set("Authorization", "Bearer secret123")
			rw := httptest.NewRecorder()
			handler.ServeHTTP(rw, req)
			if rw.Code != http.StatusOK {
				t.Errorf("GET %s: got %d, want 200", path, rw.Code)
			}
			if rw.Body.Len() == 0 {
				t.Errorf("GET %s: empty body", path)
			}
		})
	}
}

func TestWebStaticAssetsDoNotRequireAuth(t *testing.T) {
	// Static UI assets (HTML, JS, CSS) are served without
	// auth so the browser can load the login form and the JS
	// that captures ?token=... into localStorage. The
	// security boundary is the /api/* routes — those require
	// the token. The login form itself is harmless without
	// one.
	ws := newTestWebServer(t, "secret123")
	handler := ws.RegisterForTest()
	for _, path := range []string{"/", "/style.css", "/app.js"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest("GET", path, nil)
			rw := httptest.NewRecorder()
			handler.ServeHTTP(rw, req)
			if rw.Code != http.StatusOK {
				t.Errorf("unauthenticated GET %s: got %d, want 200", path, rw.Code)
			}
		})
	}
}

func TestWebAPIRoutesStillRequireAuth(t *testing.T) {
	// The /api/* routes MUST still require the token even
	// though static assets don't. Otherwise anyone who can
	// reach the host could read the source list, state, and
	// config (and rotate the token).
	ws := newTestWebServer(t, "secret123")
	handler := ws.RegisterForTest()
	for _, path := range []string{"/api/state", "/api/config", "/api/overview", "/api/sources"} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest("GET", path, nil)
			rw := httptest.NewRecorder()
			handler.ServeHTTP(rw, req)
			if rw.Code != http.StatusUnauthorized {
				t.Errorf("unauthenticated GET %s: got %d, want 401", path, rw.Code)
			}
		})
	}
}

func TestWebSourceContentTrending(t *testing.T) {
	// A github_trending source's content endpoint returns the
	// cached repo IDs as an items list (same shape as
	// html/json) so the View dialog lists known repos.
	ws := newTestWebServer(t, "secret")
	handler := ws.RegisterForTest()
	ws_state(ws).Sources["alpha"] = &state.SourceState{
		Baseline: &state.Baseline{ItemsSeen: map[string]bool{"owner/repo": true}},
		Record:   &state.Record{},
	}
	cfg := ws_cfg(ws)
	for i := range cfg.Sources {
		if cfg.Sources[i].ID == "alpha" {
			cfg.Sources[i].Type = "github_trending"
			break
		}
	}
	req := httptest.NewRequest("GET", "/api/sources/alpha/content", nil)
	req.Header.Set("Authorization", "Bearer secret")
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)
	if rw.Code != http.StatusOK {
		t.Fatalf("GET content: got %d, want 200; body=%s", rw.Code, rw.Body.String())
	}
	var got struct {
		Type  string `json:"type"`
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.NewDecoder(rw.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Type != "github_trending" {
		t.Errorf("type = %q, want github_trending", got.Type)
	}
	if len(got.Items) != 1 || got.Items[0].ID != "owner/repo" {
		t.Errorf("items = %+v, want [owner/repo]", got.Items)
	}
}

// newEmptyWebServer builds a Server whose config holds no
// sources, so the daemon can be started without any goroutine
// reaching the network.
func newEmptyWebServer(t *testing.T) *Server {
	t.Helper()
	tok := "t"
	cfg := &config.Config{
		Ntfy:    config.NtfyConfig{Topic: "test"},
		Check:   config.CheckConfig{Interval: "1h"},
		Web:     config.WebConfig{Listen: "127.0.0.1:0", Token: &tok},
		Sources: []source.Source{},
	}
	d := daemon.NewDaemon(cfg, &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}, notify.New("https://ntfy.sh", "test"), false)
	dir := t.TempDir()
	return NewServer(cfg, d, &state.State{
		Version: state.CurrentVersion,
		Sources: map[string]*state.SourceState{},
	}, dir+"/config.toml", dir+"/state.json")
}

// TestWebSourceRunWaitsForPendingReload reproduces the real
// create-then-run sequence: the API writes the config, the
// runner appears only after the fsnotify watcher reloads it,
// and the UI/CLI POSTs /run in between. That used to 404.
func TestWebSourceRunWaitsForPendingReload(t *testing.T) {
	ws := newEmptyWebServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ws_daemon(ws).Start(ctx) // parent context set; no sources yet
	defer ws_daemon(ws).Stop()

	body := `{"id":"fresh","name":"fresh","type":"json","url":"https://127.0.0.1:1"}`
	if rw := callAuth(ws, http.MethodPost, "/api/sources", "t", body); rw.Code != http.StatusCreated {
		t.Fatalf("create source: got %d; body=%s", rw.Code, rw.Body.String())
	}

	// Stand in for the fsnotify watcher: reload the server's
	// config into the daemon a beat after the write.
	go func() {
		time.Sleep(30 * time.Millisecond)
		ws_daemon(ws).Reload(ws_cfg(ws))
	}()

	oldBudget, oldDelay := triggerNowBudget, triggerNowRetryDelay
	triggerNowBudget, triggerNowRetryDelay = 2*time.Second, 5*time.Millisecond
	defer func() { triggerNowBudget, triggerNowRetryDelay = oldBudget, oldDelay }()

	rw := callAuth(ws, http.MethodPost, "/api/sources/fresh/run", "t", "")
	if rw.Code != http.StatusAccepted {
		t.Fatalf("POST /run during pending reload: got %d, want 202; body=%s", rw.Code, rw.Body.String())
	}
}

func TestWebSourceRunUnknownSource404sImmediately(t *testing.T) {
	ws := newTestWebServer(t, "tok")
	start := time.Now()
	rw := callAuth(ws, http.MethodPost, "/api/sources/nope/run", "tok", "")
	if rw.Code != http.StatusNotFound {
		t.Fatalf("POST /run unknown source: got %d, want 404", rw.Code)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Errorf("unknown source took %s, want an immediate 404", elapsed)
	}
}

func TestWebSourceRunDisabledSource404sImmediately(t *testing.T) {
	ws := newTestWebServer(t, "tok")
	disabled := false
	ws.mu.Lock()
	ws.cfg.Sources = append(ws.cfg.Sources, source.Source{
		ID: "off", Name: "off", Type: "json", URL: "https://example.com/c", Enabled: &disabled,
	})
	ws.mu.Unlock()

	start := time.Now()
	rw := callAuth(ws, http.MethodPost, "/api/sources/off/run", "tok", "")
	if rw.Code != http.StatusNotFound {
		t.Fatalf("POST /run disabled source: got %d, want 404", rw.Code)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Errorf("disabled source took %s, want an immediate 404", elapsed)
	}
}
