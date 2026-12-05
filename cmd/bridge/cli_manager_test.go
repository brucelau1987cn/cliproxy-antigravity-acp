package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func cliTestBase(t *testing.T, version string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho 'antigravity "+version+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return p
}

func cliTestServer(t *testing.T, payload []byte, version string) (*httptest.Server, cliManagerConfig) {
	t.Helper()
	hash := sha512.Sum512(payload)
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/manifest" {
			_ = json.NewEncoder(w).Encode(cliManifest{Version: version, URL: srv.URL + "/payload", SHA512: hex.EncodeToString(hash[:])})
			return
		}
		_, _ = w.Write(payload)
	}))
	t.Cleanup(srv.Close)
	return srv, cliManagerConfig{base: cliTestBase(t, "1.2.3"), dir: filepath.Join(t.TempDir(), "updates"), client: srv.Client(), manifestURL: srv.URL + "/manifest", allowURL: func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }}
}

func TestCLICheckFindsNewerOfficialManifest(t *testing.T) {
	_, cfg := cliTestServer(t, []byte("payload"), "1.3.0")
	m := newCLIManager(cfg)
	if err := m.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := m.status(context.Background())
	if s.Available == nil || s.Available.Version != "1.3.0" || !s.UpdateAvailable || s.LastChecked.IsZero() {
		t.Fatalf("unexpected status: %+v", s)
	}
}

func TestCLIManifestRejectsUntrustedDownloads(t *testing.T) {
	for _, u := range []string{"http://storage.googleapis.com/antigravity-public/antigravity-cli/p", "https://evil.google.com/p", "https://storage.googleapis.com/evil/p", "https://user:pass@storage.googleapis.com/antigravity-public/antigravity-cli/p", "https://storage.googleapis.com:444/antigravity-public/antigravity-cli/p", "https://storage.googleapis.com/antigravity-public/antigravity-cli/../evil"} {
		if cliTrustedURL(u) {
			t.Errorf("trusted %q", u)
		}
	}
	if !cliTrustedURL("https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.24/linux/cli.tar.gz") {
		t.Fatal("official URL rejected")
	}
	_ = time.Second
}

func TestCLIUpdateActivatesVerifiedPayloadAndPersists(t *testing.T) {
	_, cfg := cliTestServer(t, []byte("#!/bin/sh\necho 'antigravity 1.3.0'\n"), "1.3.0")
	m := newCLIManager(cfg)
	if err := m.update(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := m.status(context.Background())
	if s.Current.Version != "1.3.0" || s.Current.Source != "updated" || s.Current.SHA512 == "" || s.Previous == nil || s.Previous.Version != "1.2.3" {
		t.Fatalf("unexpected update %+v", s)
	}
	if m.binary() == cfg.base {
		t.Fatal("still using base")
	}
	if got := newCLIManager(cfg).binary(); got != m.binary() {
		t.Fatalf("update not persisted: %q", got)
	}
	if err := m.rollback(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m.binary() != cfg.base {
		t.Fatal("rollback did not select original binary")
	}
}

func TestCLIUpdateChecksumFailureNeverExecutesOrReplaces(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "executed")
	payload := []byte("#!/bin/sh\ntouch " + marker + "\necho 'antigravity 1.3.0'\n")
	srv, cfg := cliTestServer(t, payload, "1.3.0")
	cfg.client.Transport = &cliTamperTransport{inner: srv.Client().Transport}
	m := newCLIManager(cfg)
	if err := m.update(context.Background()); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("checksum failure expected: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("unverified payload executed")
	}
	if m.binary() != cfg.base {
		t.Fatal("failed update replaced base")
	}
}

type cliTamperTransport struct{ inner http.RoundTripper }

func (c *cliTamperTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := c.inner.RoundTrip(r)
	if err == nil && r.URL.Path == "/payload" {
		res.Body.Close()
		res.Body = io.NopCloser(strings.NewReader("tampered"))
		res.ContentLength = -1
	}
	return res, err
}

func TestCLINeverDowngradesOrAcceptsWrongVersion(t *testing.T) {
	for _, tc := range []struct{ name, manifest, actual string }{{"downgrade", "1.1.0", "1.1.0"}, {"mismatch", "1.3.0", "1.9.0"}} {
		t.Run(tc.name, func(t *testing.T) {
			_, cfg := cliTestServer(t, []byte("#!/bin/sh\necho 'antigravity "+tc.actual+"'\n"), tc.manifest)
			m := newCLIManager(cfg)
			if err := m.update(context.Background()); err == nil {
				t.Fatal("unsafe update accepted")
			}
			if m.binary() != cfg.base {
				t.Fatal("active binary changed")
			}
		})
	}
}

func cliTestArchive(t *testing.T, name string, kind byte, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: kind, Mode: 0755, Size: int64(len(data)), Linkname: "/bin/sh"}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func TestCLIUpdateExtractsOnlyRegularAntigravity(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind byte
		ok   bool
	}{{"antigravity", tar.TypeReg, true}, {"../antigravity", tar.TypeReg, false}, {"antigravity", tar.TypeSymlink, false}, {"nested/antigravity", tar.TypeReg, false}} {
		t.Run(tc.name+string(tc.kind), func(t *testing.T) {
			data := []byte("#!/bin/sh\necho 'antigravity 1.3.0'\n")
			if tc.kind == tar.TypeSymlink {
				data = nil
			}
			_, cfg := cliTestServer(t, cliTestArchive(t, tc.name, tc.kind, data), "1.3.0")
			m := newCLIManager(cfg)
			err := m.update(context.Background())
			if (err == nil) != tc.ok {
				t.Fatalf("update error=%v; want success=%v", err, tc.ok)
			}
			if !tc.ok && m.binary() != cfg.base {
				t.Fatal("unsafe archive changed active binary")
			}
		})
	}
}
func TestCLIVersionValidationDoesNotInheritCredentialsOrAccountHome(t *testing.T) {
	t.Setenv("API_KEY", "private")
	home := t.TempDir()
	t.Setenv("HOME", home)
	payload := []byte("#!/bin/sh\n[ -z \"$API_KEY\" ] || exit 1\n[ \"$HOME\" != \"" + home + "\" ] || exit 2\ntouch \"$HOME/probe\"\necho 'antigravity 1.3.0'\n")
	_, cfg := cliTestServer(t, payload, "1.3.0")
	if err := newCLIManager(cfg).update(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "probe")); !os.IsNotExist(err) {
		t.Fatal("account home was used")
	}
}
func TestCLIRejectsPersistedSymlink(t *testing.T) {
	_, cfg := cliTestServer(t, []byte("#!/bin/sh\necho 'antigravity 1.3.0'\n"), "1.3.0")
	m := newCLIManager(cfg)
	if err := m.update(context.Background()); err != nil {
		t.Fatal(err)
	}
	p := m.binary()
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cfg.base, p); err != nil {
		t.Fatal(err)
	}
	if m.binary() != cfg.base || newCLIManager(cfg).binary() != cfg.base {
		t.Fatal("symlink was selected")
	}
}

func TestCLIBootstrapInstallsOnlyWhenMissing(t *testing.T) {
	_, cfg := cliTestServer(t, []byte("#!/bin/sh\necho 'antigravity 1.3.0'\n"), "1.3.0")
	cfg.base = filepath.Join(t.TempDir(), "missing-agy")
	m := newCLIManager(cfg)
	if err := m.bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if version, err := cliInspect(context.Background(), m.binary()); err != nil || version != "1.3.0" {
		t.Fatalf("startup --version=%q %v", version, err)
	}
	// Offline restarts must use the persisted installation, not request the manifest.
	m.cfg.manifestURL = "https://offline.invalid/manifest"
	if err := m.bootstrap(context.Background()); err != nil {
		t.Fatalf("persisted bootstrap: %v", err)
	}
}
func TestCLIBootstrapKeepsExistingNoncontainerBinary(t *testing.T) {
	m := newCLIManager(cliManagerConfig{base: cliTestBase(t, "1.2.3"), dir: t.TempDir(), manifestURL: "https://offline.invalid/manifest"})
	if err := m.bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestCLIAuthenticatedRoutesAsyncUpdateConflicts(t *testing.T) {
	payload := []byte("#!/bin/sh\necho 'antigravity 1.3.0'\n")
	srv, cfg := cliTestServer(t, payload, "1.3.0")
	blocked := make(chan struct{})
	release := make(chan struct{})
	cfg.client.Transport = &cliBlockingTransport{inner: srv.Client().Transport, blocked: blocked, release: release}
	m := newCLIManager(cfg)
	defer func() {
		close(release)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			m.mu.Lock()
			busy := m.busy
			m.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Error("update worker failed to stop")
	}()
	mux := http.NewServeMux()
	m.registerRoutes(mux, "test-secret")
	request := func(method, path, body, token string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		mux.ServeHTTP(w, r)
		return w
	}
	if w := request("GET", "/admin/cli/status", "", "wrong"); w.Code != 401 {
		t.Fatalf("unauthorized %d", w.Code)
	}
	if w := request("POST", "/admin/cli/update", `{"url":"https://evil.test"}`, "test-secret"); w.Code != 400 {
		t.Fatalf("admin download override accepted: %d", w.Code)
	}
	start := time.Now()
	if w := request("POST", "/admin/cli/update", "{}", "test-secret"); w.Code != 202 {
		t.Fatalf("async %d: %s", w.Code, w.Body.String())
	}
	if time.Since(start) > time.Second {
		t.Fatal("update blocked HTTP response")
	}
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("no update worker")
	}
	for _, p := range []string{"update", "check", "rollback"} {
		if w := request("POST", "/admin/cli/"+p, "{}", "test-secret"); w.Code != 409 {
			t.Errorf("busy %s returned %d", p, w.Code)
		}
	}
	if w := request("GET", "/admin/cli/status", "", "test-secret"); w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"updating"`) {
		t.Fatalf("status %d %s", w.Code, w.Body.String())
	}
}

type cliBlockingTransport struct {
	inner   http.RoundTripper
	blocked chan struct{}
	release chan struct{}
}

func (c *cliBlockingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path == "/payload" {
		close(c.blocked)
		select {
		case <-c.release:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return c.inner.RoundTrip(r)
}

func TestCLIRollbackRejectsSymlinkBeforeExecution(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "bad-execution")
	_, cfg := cliTestServer(t, []byte("#!/bin/sh\necho 'antigravity 1.3.0'\n"), "1.3.0")
	m := newCLIManager(cfg)
	if err := m.update(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Make an updated previous slot, then replace it with a symlink carrying the same version.
	prior := m.current
	m.current = nil
	m.previous = prior
	malicious := filepath.Join(t.TempDir(), "malicious")
	if err := os.WriteFile(malicious, []byte("#!/bin/sh\ntouch "+marker+"\necho 'antigravity 1.3.0'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	os.Remove(prior.Path)
	if err := os.Symlink(malicious, prior.Path); err != nil {
		t.Fatal(err)
	}
	if err := m.rollback(context.Background()); err == nil {
		t.Fatal("symlink rollback accepted")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("symlink executed before validation")
	}
}
func TestCLIDownloadLimitsPreserveActiveBinary(t *testing.T) {
	_, cfg := cliTestServer(t, []byte(strings.Repeat("x", 2048)), "1.3.0")
	cfg.downloadLimit = 1024
	m := newCLIManager(cfg)
	if err := m.update(context.Background()); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Fatalf("oversized payload: %v", err)
	}
	if m.binary() != cfg.base {
		t.Fatal("oversized payload replaced binary")
	}
}
func TestCLIFailedUpdatePreservesInstalledVersion(t *testing.T) {
	_, cfg := cliTestServer(t, []byte("#!/bin/sh\necho 'antigravity 1.3.0'\n"), "1.3.0")
	m := newCLIManager(cfg)
	if err := m.update(context.Background()); err != nil {
		t.Fatal(err)
	}
	path := m.binary()
	m.cfg.manifestURL = "https://offline.invalid/manifest"
	if err := m.update(context.Background()); err == nil {
		t.Fatal("expected failed update")
	}
	if m.binary() != path || newCLIManager(cfg).binary() != path {
		t.Fatal("failed update changed installed version")
	}
}
func TestCLILiveOfficialBootstrap(t *testing.T) {
	if os.Getenv("CPA_TEST_LIVE_CLI") != "1" {
		t.Skip("explicit network download opt-in required")
	}
	dir := t.TempDir()
	m := newCLIManager(cliManagerConfig{base: filepath.Join(dir, "missing-agy"), dir: filepath.Join(dir, "updates")})
	if err := m.bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	s := m.status(context.Background())
	reloaded := newCLIManager(m.cfg)
	if reloaded.binary() != m.binary() {
		t.Fatal("official installation integrity did not survive reload")
	}
	if err := reloaded.bootstrap(context.Background()); err != nil {
		t.Fatalf("official offline-ready restart: %v", err)
	}
	if s.Error != "" || s.Current.Version == "" || s.Current.Source != "updated" {
		t.Fatalf("official startup: %+v", s)
	}
	t.Logf("official bootstrap SHA512-verified and isolated --version: %s", s.Current.Version)
}

func TestCLIArchiveAllowsOfficialLargeExecutable(t *testing.T) {
	// The live official 1.5.24 tar member is 288138216 bytes (>256 MiB download ceiling).
	if cliMaxExtract < 288138216 {
		t.Fatal("official executable exceeds extraction ceiling")
	}
}
func TestCLIPersistedDirectorySymlinkIsRejected(t *testing.T) {
	_, cfg := cliTestServer(t, []byte("#!/bin/sh\necho 'antigravity 1.3.0'\n"), "1.3.0")
	m := newCLIManager(cfg)
	if err := m.update(context.Background()); err != nil {
		t.Fatal(err)
	}
	actual := cfg.dir + "-real"
	if err := os.Rename(cfg.dir, actual); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(actual)
	if err := os.Symlink(actual, cfg.dir); err != nil {
		t.Fatal(err)
	}
	if got := newCLIManager(cfg).binary(); got != cfg.base {
		t.Fatalf("selected binary through symlink directory: %s", got)
	}
}
func TestCLIOfficialIntegrationDefaults(t *testing.T) {
	previous := officialCLIInstance
	officialCLIInstance = nil
	officialCLIOnce = sync.Once{}
	t.Cleanup(func() {
		officialCLIInstance = previous
		officialCLIOnce = sync.Once{}
		if previous != nil {
			officialCLIOnce.Do(func() {})
		}
	})
	home := t.TempDir()
	base := cliTestBase(t, "1.2.3")
	t.Setenv("HOME", home)
	t.Setenv("AGY_BINARY", base)
	t.Setenv("AGY_UPDATE_DIR", "")
	if err := bootstrapOfficialCLI(context.Background()); err != nil {
		t.Fatal(err)
	}
	if officialAGYBinary() != base || officialCLIManager().cfg.dir != filepath.Join(home, ".cpa-cli") {
		t.Fatal("integration defaults incorrect")
	}
	mux := http.NewServeMux()
	registerOfficialCLIRoutes(mux, "secret")
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/admin/cli/status", nil)
	r.Header.Set("Authorization", "Bearer secret")
	mux.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("official status handler: %d", w.Code)
	}
}

func TestCLIRedirectNeverReachesUntrustedServer(t *testing.T) {
	var reached atomic.Bool
	untrusted := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Store(true) }))
	defer untrusted.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, untrusted.URL+"/payload", http.StatusFound)
	}))
	defer srv.Close()
	cfg := cliManagerConfig{client: srv.Client(), manifestURL: srv.URL + "/manifest", base: cliTestBase(t, "1.2.3"), dir: t.TempDir(), allowURL: func(u string) bool { return strings.HasPrefix(u, srv.URL+"/") }}
	if err := newCLIManager(cfg).check(context.Background()); err == nil {
		t.Fatal("untrusted redirect accepted")
	}
	if reached.Load() {
		t.Fatal("request sent to untrusted redirect target")
	}
}
func TestCLIBootstrapReportsMissingBinaryDownloadFailure(t *testing.T) {
	dir := t.TempDir()
	m := newCLIManager(cliManagerConfig{base: filepath.Join(dir, "missing"), dir: filepath.Join(dir, "updates"), manifestURL: "https://offline.invalid/manifest"})
	if err := m.bootstrap(context.Background()); err == nil || !strings.Contains(err.Error(), "bootstrap failed") {
		t.Fatalf("missing bootstrap failure: %v", err)
	}
	if _, err := os.Stat(m.binary()); !os.IsNotExist(err) {
		t.Fatal("failed bootstrap left an active executable")
	}
}
func TestCLIVersionCommandDeadline(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexec /bin/sleep 10\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	started := time.Now()
	if _, err := cliInspect(ctx, p); err == nil {
		t.Fatal("hanging version command succeeded")
	}
	if time.Since(started) > time.Second {
		t.Fatal("version subprocess exceeded deadline")
	}
}
func TestCLIStatusHasStableUIFields(t *testing.T) {
	_, cfg := cliTestServer(t, []byte("payload"), "1.3.0")
	m := newCLIManager(cfg)
	if err := m.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(m.status(context.Background()))
	var v map[string]any
	json.Unmarshal(data, &v)
	if v["current_version"] != "1.2.3" || v["available_version"] != "1.3.0" || v["previous_version"] != "" || v["checked_at"] == nil || v["error"] != "" {
		t.Fatalf("UI status: %s", data)
	}
}
func TestCLIStatusInspectsBaseInIsolation(t *testing.T) {
	m := newCLIManager(cliManagerConfig{base: cliTestBase(t, "1.2.3"), dir: filepath.Join(t.TempDir(), "updates")})
	s := m.status(context.Background())
	if s.Current.Version != "1.2.3" || s.Current.Source != "base" || s.State != "idle" {
		t.Fatalf("unexpected status: %+v", s)
	}
	if m.binary() != m.cfg.base {
		t.Fatal("base not resolved")
	}
}
