package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProbeRawOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != probeUA {
			t.Errorf("User-Agent = %q, want %q", got, probeUA)
		}
		rw.Write([]byte("<html><body>hello</body></html>"))
	}))
	defer srv.Close()

	rep := probe(srv.URL, probeOptions{})
	if rep.StatusCode != http.StatusOK {
		t.Errorf("StatusCode = %d, want 200", rep.StatusCode)
	}
	if rep.BodyBytes != len("<html><body>hello</body></html>") {
		t.Errorf("BodyBytes = %d", rep.BodyBytes)
	}
	if rep.Challenge != "" {
		t.Errorf("Challenge = %q, want none", rep.Challenge)
	}
}

func TestProbeReported403(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusForbidden)
		rw.Write([]byte("<title>Just a moment...</title>"))
	}))
	defer srv.Close()

	rep := probe(srv.URL, probeOptions{})
	if rep.StatusCode != http.StatusForbidden {
		t.Errorf("StatusCode = %d, want 403", rep.StatusCode)
	}
	if !strings.HasPrefix(rep.Challenge, "Cloudflare") {
		t.Errorf("Challenge = %q, want Cloudflare", rep.Challenge)
	}
	if !strings.Contains(rep.Human(), "NOT pollable") {
		t.Errorf("Human() = %q, want a NOT pollable verdict", rep.Human())
	}
}

func TestProbeRunsRealFetcher(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(`<!DOCTYPE html><html><body>
			<main><h1>Openprinter</h1><p>Pre-order campaign</p></main>
		</body></html>`))
	}))
	defer srv.Close()

	rep := probe(srv.URL, probeOptions{Type: "page_llm"})
	if rep.FetchError != "" {
		t.Fatalf("FetchError = %q, want none", rep.FetchError)
	}
	if rep.Items != 1 {
		t.Fatalf("Items = %d, want 1", rep.Items)
	}
	if !strings.Contains(rep.Preview, "Pre-order campaign") {
		t.Errorf("Preview = %q, want the main text", rep.Preview)
	}
	if !strings.Contains(rep.Human(), "verdict:   pollable") {
		t.Errorf("Human() = %q, want a pollable verdict", rep.Human())
	}
}

func TestProbeFetcherErrorSurfaces(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	rep := probe(srv.URL, probeOptions{Type: "page_llm"})
	if !strings.Contains(rep.FetchError, "403") {
		t.Errorf("FetchError = %q, want it to mention 403", rep.FetchError)
	}
}

func TestProbeUnknownTypeValidates(t *testing.T) {
	rep := probe("https://example.com", probeOptions{Type: "nope"})
	if !strings.Contains(rep.FetchError, "unknown type") {
		t.Errorf("FetchError = %q, want an unknown-type error", rep.FetchError)
	}
}

func TestTruncateRunes(t *testing.T) {
	if got := truncate("héllo wörld", 5); got != "héllo…" {
		t.Errorf("truncate = %q, want %q", got, "héllo…")
	}
	if got := truncate("short", 10); got != "short" {
		t.Errorf("truncate = %q, want the input unchanged", got)
	}
}
