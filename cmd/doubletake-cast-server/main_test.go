package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func newTestServer(t *testing.T, script string, grace time.Duration) *httptest.Server {
	t.Helper()
	s := &server{cast: script, grace: grace, logger: log.New(io.Discard, "", 0)}
	ts := httptest.NewServer(s.routes())
	t.Cleanup(ts.Close)
	return ts
}

// writeCastStub creates a stand-in for scripts/doubletake-cast.
func writeCastStub(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell script")
	}
	path := filepath.Join(t.TempDir(), "doubletake-cast")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func postCast(t *testing.T, ts *httptest.Server, body string) (int, castResponse) {
	t.Helper()
	resp, err := http.Post(ts.URL+"/cast", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out castResponse
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("response is not JSON: %v\n%s", err, data)
	}
	return resp.StatusCode, out
}

func TestHealth(t *testing.T) {
	ts := newTestServer(t, "/bin/true", time.Second)

	resp, err := http.Get(ts.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var health healthResponse
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		t.Fatal(err)
	}
	if !health.OK || health.Service != "doubletake-cast-server" || health.Cast != "/bin/true" {
		t.Fatalf("unexpected health payload: %+v", health)
	}

	resp2, err := http.Post(ts.URL+"/health", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /health status = %d, want 405", resp2.StatusCode)
	}
	if got := resp2.Header.Get("Allow"); got != "GET, HEAD" {
		t.Fatalf("Allow = %q", got)
	}
}

func TestCastRejectsBadRequests(t *testing.T) {
	ts := newTestServer(t, "/bin/true", time.Second)
	media := filepath.Join(t.TempDir(), "clip.mkv")
	if err := os.WriteFile(media, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		method      string
		contentType string
		body        string
		wantStatus  int
	}{
		{"wrong method", http.MethodGet, "application/json", "", http.StatusMethodNotAllowed},
		{"wrong content type", http.MethodPost, "text/plain", `{"url":"http://example.net/a"}`, http.StatusUnsupportedMediaType},
		{"missing content type", http.MethodPost, "", `{"url":"http://example.net/a"}`, http.StatusUnsupportedMediaType},
		{"broken json", http.MethodPost, "application/json", `{"url":`, http.StatusBadRequest},
		{"trailing json", http.MethodPost, "application/json", `{"url":"http://example.net/a"}{}`, http.StatusBadRequest},
		{"empty url", http.MethodPost, "application/json", `{}`, http.StatusBadRequest},
		{"relative path", http.MethodPost, "application/json", `{"url":"clip.mkv"}`, http.StatusBadRequest},
		{"unsupported scheme", http.MethodPost, "application/json", `{"url":"ftp://example.net/a"}`, http.StatusBadRequest},
		{"no host", http.MethodPost, "application/json", `{"url":"http:///a"}`, http.StatusBadRequest},
		{"space in url", http.MethodPost, "application/json", `{"url":"http://example.net/a b"}`, http.StatusBadRequest},
		{"missing file", http.MethodPost, "application/json", `{"url":"/nonexistent/clip.mkv"}`, http.StatusBadRequest},
		{"bad target", http.MethodPost, "application/json", `{"url":"` + media + `","target":"a;b"}`, http.StatusBadRequest},
		{"oversized body", http.MethodPost, "application/json", `{"url":"http://example.net/` + strings.Repeat("a", maxBodyBytes) + `"}`, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequest(tc.method, ts.URL+"/cast", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if tc.contentType != "" {
				req.Header.Set("Content-Type", tc.contentType)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				body, _ := io.ReadAll(resp.Body)
				t.Fatalf("status = %d, want %d (body: %s)", resp.StatusCode, tc.wantStatus, body)
			}
			if tc.wantStatus == http.StatusMethodNotAllowed && resp.Header.Get("Allow") != "POST" {
				t.Fatalf("Allow = %q", resp.Header.Get("Allow"))
			}
		})
	}
}

func TestCastRunsScript(t *testing.T) {
	argFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("CAST_STUB_ARGS", argFile)
	script := writeCastStub(t, `printf '%s\n' "$@" > "$CAST_STUB_ARGS"; echo "cast started"`)
	ts := newTestServer(t, script, 5*time.Second)

	media := filepath.Join(t.TempDir(), "clip with spaces.mkv")
	if err := os.WriteFile(media, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	status, body := postCast(t, ts, `{"url":`+quoteJSON(media)+`,"target":"192.0.2.11"}`)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %+v)", status, body)
	}
	if !body.OK || body.State != "finished" || body.Source != media || body.Target != "192.0.2.11" {
		t.Fatalf("unexpected response: %+v", body)
	}
	args, err := os.ReadFile(argFile)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(args), media+"\n192.0.2.11\n"; got != want {
		t.Fatalf("script args = %q, want %q", got, want)
	}
}

func TestCastWithoutTarget(t *testing.T) {
	argFile := filepath.Join(t.TempDir(), "args")
	t.Setenv("CAST_STUB_ARGS", argFile)
	script := writeCastStub(t, `printf '%s\n' "$#" > "$CAST_STUB_ARGS"`)
	ts := newTestServer(t, script, 5*time.Second)

	status, body := postCast(t, ts, `{"url":"https://example.net/movie.mp4?token=1"}`)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %+v)", status, body)
	}
	args, err := os.ReadFile(argFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(args); got != "1\n" {
		t.Fatalf("script got %q arguments, want 1", strings.TrimSpace(got))
	}
}

func TestCastReportsScriptFailure(t *testing.T) {
	script := writeCastStub(t, `echo "error: already connected or connecting to 192.0.2.11" >&2; exit 3`)
	ts := newTestServer(t, script, 5*time.Second)

	status, body := postCast(t, ts, `{"url":"https://example.net/movie.mp4"}`)
	if status != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (body: %+v)", status, body)
	}
	if body.OK || body.State != "failed" {
		t.Fatalf("unexpected response: %+v", body)
	}
	if !strings.Contains(body.Output, "already connected") {
		t.Fatalf("output = %q, want the script's stderr", body.Output)
	}
	if !strings.Contains(body.Error, "exit status 3") {
		t.Fatalf("error = %q, want the exit status", body.Error)
	}
}

func TestCastLeavesLongCastRunning(t *testing.T) {
	script := writeCastStub(t, `sleep 2`)
	ts := newTestServer(t, script, 50*time.Millisecond)

	status, body := postCast(t, ts, `{"url":"https://example.net/movie.mp4"}`)
	if status != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (body: %+v)", status, body)
	}
	if !body.OK || body.State != "running" {
		t.Fatalf("unexpected response: %+v", body)
	}
}

func TestCastCannotStartScript(t *testing.T) {
	ts := newTestServer(t, filepath.Join(t.TempDir(), "missing"), time.Second)

	status, body := postCast(t, ts, `{"url":"https://example.net/movie.mp4"}`)
	if status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body: %+v)", status, body)
	}
	if !strings.Contains(body.Error, "cannot run") {
		t.Fatalf("error = %q", body.Error)
	}
}

func TestValidateSource(t *testing.T) {
	dir := t.TempDir()
	media := filepath.Join(dir, "clip.mkv")
	if err := os.WriteFile(media, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		source string
		want   string
		err    string
	}{
		{"https", "https://example.net/movie.mp4?token=1", "https://example.net/movie.mp4?token=1", ""},
		{"http", "http://example.net/a", "http://example.net/a", ""},
		{"uppercase scheme", "HTTPS://example.net/a", "HTTPS://example.net/a", ""},
		{"absolute path", media, media, ""},
		{"empty", "", "", "required"},
		{"blank", "   ", "", "required"},
		{"too long", "http://example.net/" + strings.Repeat("a", maxSourceBytes), "", "longer than"},
		{"leading dash", "-rf", "", "must not start"},
		{"control character", "http://example.net/a\nb", "", "control character"},
		{"no scheme but colon", "javascript:alert(1)", "", "absolute path"},
		{"relative", "clip.mkv", "", "absolute path"},
		{"ftp", "ftp://example.net/a", "", "unsupported URL scheme"},
		{"no host", "http:///a", "", "requires a host"},
		{"space", "http://example.net/a b", "", "space"},
		{"missing", filepath.Join(dir, "nope.mkv"), "", "media file"},
		{"directory", dir, "", "not a regular file"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateSource(tc.source)
			if tc.err != "" {
				if err == nil {
					t.Fatalf("validateSource(%q) = %q, want error", tc.source, got)
				}
				if !strings.Contains(err.Error(), tc.err) {
					t.Fatalf("error = %q, want it to contain %q", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateSource(%q): %v", tc.source, err)
			}
			if got != tc.want {
				t.Fatalf("validateSource(%q) = %q, want %q", tc.source, got, tc.want)
			}
		})
	}

	t.Run("file URLs", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("file URL paths are POSIX here")
		}
		ok := []string{"file://" + media, "file://localhost" + media}
		for _, source := range ok {
			if got, err := validateSource(source); err != nil || got != source {
				t.Fatalf("validateSource(%q) = %q, %v", source, got, err)
			}
		}
		bad := map[string]string{
			"file://example.net" + media: "local path",
			"file://" + media + "?x=1":   "query or fragment",
			"file://" + media + "#t=5":   "query or fragment",
			"file://relative/x.mkv":      "local path",
			"file:/relative/x.mkv":       "absolute path",
		}
		for source, want := range bad {
			got, err := validateSource(source)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("validateSource(%q) = %q, %v; want error containing %q", source, got, err, want)
			}
		}
	})
}

func TestValidateTarget(t *testing.T) {
	ok := map[string]string{
		"":               "",
		"  ":             "",
		"192.168.8.182":  "192.168.8.182",
		"tv.local":       "tv.local",
		"fe80::1%eth0":   "fe80::1%eth0",
		" 192.168.8.182": "192.168.8.182",
	}
	for in, want := range ok {
		got, err := validateTarget(in)
		if err != nil || got != want {
			t.Fatalf("validateTarget(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{"-oops", "192.168.8.182;id", "host name", "a/b", strings.Repeat("a", 254)}
	for _, in := range bad {
		if got, err := validateTarget(in); err == nil {
			t.Fatalf("validateTarget(%q) = %q, want error", in, got)
		}
	}
}

func TestCheckLoopback(t *testing.T) {
	ok := []string{"127.0.0.1:8765", "localhost:8765", "[::1]:8765", "127.0.0.2:1"}
	for _, addr := range ok {
		if err := checkLoopback(addr); err != nil {
			t.Fatalf("checkLoopback(%q): %v", addr, err)
		}
	}
	bad := []string{"0.0.0.0:8765", ":8765", "192.168.8.1:8765", "example.net:8765", "127.0.0.1", "[::]:8765"}
	for _, addr := range bad {
		if err := checkLoopback(addr); err == nil {
			t.Fatalf("checkLoopback(%q) accepted a non-loopback address", addr)
		}
	}
}

func TestResolveCastScript(t *testing.T) {
	script := writeCastStub(t, `exit 0`)

	if got, err := resolveCastScript(script); err != nil || got != script {
		t.Fatalf("explicit path = %q, %v", got, err)
	}
	if _, err := resolveCastScript(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing explicit path was accepted")
	}

	t.Setenv("DOUBLETAKE_CAST", script)
	if got, err := resolveCastScript(""); err != nil || got != script {
		t.Fatalf("DOUBLETAKE_CAST = %q, %v", got, err)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "doubletake-cast")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DOUBLETAKE_CAST", "")
	t.Setenv("PATH", dir)
	if got, err := resolveCastScript(""); err != nil || got != path {
		t.Fatalf("PATH lookup = %q, %v", got, err)
	}

	// A directory is never a valid wrapper.
	if _, err := resolveCastScript(dir); err == nil {
		t.Fatal("a directory was accepted as the wrapper")
	}
}

func quoteJSON(s string) string {
	data, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(data)
}
