// Command doubletake-cast-server is a loopback-only HTTP front end for
// doubletake-cast.
//
// It accepts POST /cast with {"url": "...", "target": "..."} and runs the same
// casting logic as the command-line wrapper, so a bookmarklet, a phone
// shortcut, or any script can put a Stremio link on the TV. GET /health reports
// liveness.
//
// The listener refuses addresses that are not loopback. /cast requires a JSON
// body, which makes a cross-origin browser request need a CORS preflight that
// this server never grants, so a web page cannot silently cast to the receiver.
// The only program the server runs is doubletake-cast.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"doubletake/internal/version"
)

const (
	defaultAddr    = "127.0.0.1:8765"
	maxBodyBytes   = 64 << 10
	maxSourceBytes = 8192
	defaultGrace   = 3 * time.Second
)

type castRequest struct {
	URL    string `json:"url"`
	Target string `json:"target,omitempty"`
}

type castResponse struct {
	OK     bool   `json:"ok"`
	Source string `json:"source,omitempty"`
	Target string `json:"target,omitempty"`
	State  string `json:"state,omitempty"`
	Output string `json:"output,omitempty"`
	Error  string `json:"error,omitempty"`
}

type healthResponse struct {
	OK      bool   `json:"ok"`
	Service string `json:"service"`
	Version string `json:"version"`
	Cast    string `json:"cast"`
	PID     int    `json:"pid"`
}

type server struct {
	cast   string
	grace  time.Duration
	logger *log.Logger
}

func main() {
	addr := flag.String("addr", defaultAddr, "listen address; must be a loopback address")
	castPath := flag.String("cast", "", "doubletake-cast executable (default: $DOUBLETAKE_CAST, then PATH, then scripts/doubletake-cast)")
	grace := flag.Duration("grace", defaultGrace, "how long to wait for a cast command before reporting it as running")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("doubletake-cast-server %s\n", version.String())
		return
	}
	if err := checkLoopback(*addr); err != nil {
		log.Fatalf("refusing to start: %v", err)
	}
	if *grace <= 0 {
		log.Fatalf("-grace must be positive")
	}
	script, err := resolveCastScript(*castPath)
	if err != nil {
		log.Fatalf("%v", err)
	}

	s := &server{cast: script, grace: *grace, logger: log.New(os.Stderr, "", log.LstdFlags)}
	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           s.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() { errCh <- httpServer.ListenAndServe() }()
	s.logger.Printf("listening on http://%s (cast: %s)", *addr, script)

	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("serve: %v", err)
		}
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			s.logger.Printf("shutdown: %v", err)
		}
		if err := <-errCh; err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Printf("serve: %v", err)
		}
	}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/cast", s.handleCast)
	return s.withLogging(mux)
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, castResponse{Error: "use GET"})
		return
	}
	writeJSON(w, http.StatusOK, healthResponse{
		OK:      true,
		Service: "doubletake-cast-server",
		Version: version.String(),
		Cast:    s.cast,
		PID:     os.Getpid(),
	})
}

func (s *server) handleCast(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, castResponse{Error: "use POST"})
		return
	}
	// Requiring JSON also means a cross-origin form or no-cors request cannot
	// reach the handler without a preflight this server never approves.
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, castResponse{Error: "Content-Type must be application/json"})
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, castResponse{Error: "read body: " + err.Error()})
		return
	}
	if len(body) > maxBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, castResponse{Error: "request body is too large"})
		return
	}
	var req castRequest
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, castResponse{Error: "invalid JSON body: " + err.Error()})
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeJSON(w, http.StatusBadRequest, castResponse{Error: "request body must contain exactly one JSON object"})
		return
	}

	source, err := validateSource(req.URL)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, castResponse{Error: err.Error()})
		return
	}
	target, err := validateTarget(req.Target)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, castResponse{Error: err.Error()})
		return
	}

	s.logger.Printf("cast: %s -> %s", source, targetOrAutomatic(target))
	result := s.runCast(r.Context(), source, target)
	if result.body.OK {
		s.logger.Printf("cast %s: %s", result.body.State, result.body.Source)
	} else {
		s.logger.Printf("cast failed: %s", result.body.Error)
	}
	writeJSON(w, result.status, result.body)
}

type castResult struct {
	status int
	body   castResponse
}

// runCast starts doubletake-cast, waits up to s.grace for it to finish, and
// leaves it running otherwise. A direct (daemon-less) cast plays for the whole
// media duration, so blocking the request until it exits would be wrong.
func (s *server) runCast(ctx context.Context, source, target string) castResult {
	args := []string{source}
	if target != "" {
		args = append(args, target)
	}

	logFile, err := os.CreateTemp("", "doubletake-cast-*.log")
	if err != nil {
		return castResult{http.StatusInternalServerError, castResponse{
			Error: "cannot create a log file: " + err.Error(),
		}}
	}
	name := logFile.Name()
	detached := false
	defer func() {
		if !detached {
			logFile.Close()
			os.Remove(name)
		}
	}()

	cmd := exec.Command(s.cast, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	setProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return castResult{http.StatusInternalServerError, castResponse{
			Error: "cannot run " + s.cast + ": " + err.Error(),
		}}
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	detach := func() {
		detached = true
		go func() {
			<-done
			logFile.Close()
			os.Remove(name)
		}()
	}

	select {
	case err := <-done:
		output := readOutput(logFile)
		body := castResponse{Source: source, Target: target, Output: output}
		if err != nil {
			body.State = "failed"
			body.Error = "doubletake-cast failed: " + err.Error()
			return castResult{http.StatusBadGateway, body}
		}
		body.OK = true
		body.State = "finished"
		return castResult{http.StatusOK, body}
	case <-time.After(s.grace):
		detach()
		return castResult{http.StatusAccepted, castResponse{OK: true, Source: source, Target: target, State: "running"}}
	case <-ctx.Done():
		detach()
		return castResult{http.StatusAccepted, castResponse{OK: true, Source: source, Target: target, State: "running"}}
	}
}

func readOutput(f *os.File) string {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func targetOrAutomatic(target string) string {
	if target == "" {
		return "auto"
	}
	return target
}

// validateSource accepts an HTTP(S) URL, a file:// URL, or an absolute local
// path. Everything else is refused before doubletake-cast is started.
func validateSource(raw string) (string, error) {
	source := strings.TrimSpace(raw)
	if source == "" {
		return "", errors.New("url is required")
	}
	if len(source) > maxSourceBytes {
		return "", fmt.Errorf("url is longer than %d bytes", maxSourceBytes)
	}
	if strings.HasPrefix(source, "-") {
		return "", errors.New("url must not start with '-'")
	}
	for _, r := range source {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("url contains a control character")
		}
	}

	if i := strings.Index(source, "://"); i >= 0 {
		scheme := strings.ToLower(source[:i])
		switch scheme {
		case "http", "https":
			u, err := url.Parse(source)
			if err != nil {
				return "", fmt.Errorf("invalid URL: %v", err)
			}
			if u.Hostname() == "" {
				return "", errors.New("URL requires a host")
			}
			if strings.ContainsRune(source, ' ') {
				return "", errors.New("URL contains a space; percent-encode it")
			}
			return source, nil
		case "file":
			u, err := url.Parse(source)
			if err != nil {
				return "", fmt.Errorf("invalid file URL: %v", err)
			}
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				return "", errors.New("file URL must refer to a local path")
			}
			if u.RawQuery != "" || u.Fragment != "" {
				return "", errors.New("file URL must not carry a query or fragment")
			}
			if !strings.HasPrefix(u.Path, "/") {
				return "", errors.New("file URL must use an absolute path")
			}
			return source, nil
		default:
			return "", fmt.Errorf("unsupported URL scheme %q (use http, https, or file)", scheme)
		}
	}

	if !filepath.IsAbs(source) {
		return "", errors.New("a local media source must be an absolute path or a file:// URL")
	}
	info, err := os.Stat(source)
	if err != nil {
		return "", fmt.Errorf("media file: %v", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("media source %s is not a regular file", source)
	}
	return filepath.Clean(source), nil
}

// validateTarget accepts an empty target (the wrapper picks one) or a plain
// host name / IP address.
func validateTarget(raw string) (string, error) {
	target := strings.TrimSpace(raw)
	if target == "" {
		return "", nil
	}
	if len(target) > 253 {
		return "", errors.New("target is too long")
	}
	if strings.HasPrefix(target, "-") {
		return "", errors.New("target must not start with '-'")
	}
	for _, r := range target {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == ':', r == '-', r == '_', r == '%':
		default:
			return "", fmt.Errorf("target %q contains an invalid character: %q", target, r)
		}
	}
	return target, nil
}

func checkLoopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %v", addr, err)
	}
	if port == "" {
		return fmt.Errorf("listen address %q has no port", addr)
	}
	if host == "" {
		return fmt.Errorf("listen address %q binds every interface; use 127.0.0.1:%s", addr, port)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("listen address %q is not an IP address", addr)
	}
	if !ip.IsLoopback() {
		return fmt.Errorf("listen address %q is not loopback", addr)
	}
	return nil
}

// resolveCastScript finds the wrapper: an explicit path, $DOUBLETAKE_CAST, the
// PATH, then a development checkout next to the working directory or binary.
func resolveCastScript(explicit string) (string, error) {
	if explicit != "" {
		return checkCastScript(explicit)
	}
	if env := os.Getenv("DOUBLETAKE_CAST"); env != "" {
		return checkCastScript(env)
	}
	if path, err := exec.LookPath("doubletake-cast"); err == nil {
		return path, nil
	}
	for _, base := range searchBases() {
		for _, candidate := range []string{
			filepath.Join(base, "scripts", "doubletake-cast"),
			filepath.Join(base, "doubletake-cast"),
		} {
			if path, err := checkCastScript(candidate); err == nil {
				return path, nil
			}
		}
	}
	return "", errors.New("cannot find doubletake-cast: install it in PATH, pass -cast, or set DOUBLETAKE_CAST")
}

func checkCastScript(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("doubletake-cast: %v", err)
	}
	if info.IsDir() {
		return "", fmt.Errorf("doubletake-cast: %s is a directory", path)
	}
	return path, nil
}

func searchBases() []string {
	var bases []string
	seen := make(map[string]bool)
	add := func(dir string) {
		if dir == "" {
			return
		}
		dir, err := filepath.Abs(dir)
		if err != nil || seen[dir] {
			return
		}
		seen[dir] = true
		bases = append(bases, dir)
	}
	if wd, err := os.Getwd(); err == nil {
		add(wd)
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		add(dir)
		add(filepath.Dir(dir))
	}
	return bases
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(value)
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (s *server) withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		s.logger.Printf("%s %s %d %s", r.Method, r.URL.Path, rec.status, time.Since(start).Round(time.Millisecond))
	})
}
