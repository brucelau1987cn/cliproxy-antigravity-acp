package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

type cliManagerConfig struct {
	base, dir     string
	client        *http.Client
	downloadLimit int64
	manifestURL   string
	allowURL      func(string) bool // Internal-only test injection; never accepted over HTTP.
	onActivate    func()
}
type cliManifest struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA512  string `json:"sha512"`
}
type cliVersion struct {
	Version      string `json:"version"`
	Path         string `json:"path"`
	Source       string `json:"source"`
	SHA512       string `json:"sha512,omitempty"`
	BinarySHA512 string `json:"-"`
}
type cliStatus struct {
	Current          cliVersion   `json:"current"`
	Previous         *cliVersion  `json:"previous,omitempty"`
	State            string       `json:"state"`
	Error            string       `json:"error"`
	CurrentVersion   string       `json:"current_version"`
	AvailableVersion string       `json:"available_version"`
	PreviousVersion  string       `json:"previous_version"`
	CheckedAt        time.Time    `json:"checked_at"`
	Available        *cliManifest `json:"available,omitempty"`
	UpdateAvailable  bool         `json:"update_available"`
	LastChecked      time.Time    `json:"last_checked,omitempty"`
}
type cliManager struct {
	mu                sync.Mutex
	cfg               cliManagerConfig
	available         *cliManifest
	checked           time.Time
	current, previous *cliVersion
	busy              bool
	state, lastError  string
}
type cliDiskVersion struct{ Version, File, SHA512, BinarySHA512 string }
type cliDiskState struct{ Current, Previous *cliDiskVersion }

func newCLIManager(cfg cliManagerConfig) *cliManager {
	if cfg.downloadLimit <= 0 || cfg.downloadLimit > cliMaxDownload {
		cfg.downloadLimit = cliMaxDownload
	}
	if cfg.manifestURL == "" {
		cfg.manifestURL = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/linux_" + runtime.GOARCH + ".json"
	}
	if cfg.allowURL == nil {
		cfg.allowURL = cliTrustedURL
	}
	var client http.Client
	if cfg.client != nil {
		client = *cfg.client
	}
	client.Timeout = 3 * time.Minute
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 || !cfg.allowURL(req.URL.String()) {
			return errors.New("untrusted CLI redirect")
		}
		return nil
	}
	cfg.client = &client
	m := &cliManager{cfg: cfg, state: "idle"}
	m.load()
	return m
}
func cliTrustedURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || path.Clean(u.Path) != u.Path {
		return false
	}
	return (u.Host == "storage.googleapis.com" && strings.HasPrefix(u.Path, "/antigravity-public/antigravity-cli/")) || (u.Host == "antigravity-cli-auto-updater-974169037036.us-central1.run.app" && (u.Path == "/manifests/linux_amd64.json" || u.Path == "/manifests/linux_arm64.json"))
}
func cliCompare(a, b string) int {
	aa, bb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < 3; i++ {
		if len(aa) <= i || len(bb) <= i {
			return 0
		}
		x, _ := strconv.ParseUint(aa[i], 10, 64)
		y, _ := strconv.ParseUint(bb[i], 10, 64)
		if x < y {
			return -1
		}
		if x > y {
			return 1
		}
	}
	return 0
}
func (m *cliManager) fetch(ctx context.Context, raw string) (*http.Response, error) {
	if !m.cfg.allowURL(raw) {
		return nil, errors.New("untrusted CLI download URL")
	}
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return nil, errors.New("invalid CLI download URL")
	}
	res, err := m.cfg.client.Do(req)
	if err != nil {
		return nil, errors.New("official CLI download failed")
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, errors.New("official CLI server returned an unsuccessful response")
	}
	return res, nil
}
func (m *cliManager) check(ctx context.Context) error {
	res, err := m.fetch(ctx, m.cfg.manifestURL)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(data) > 65536 {
		return errors.New("CLI manifest exceeds limit or cannot be read")
	}
	var v cliManifest
	if json.Unmarshal(data, &v) != nil || !regexp.MustCompile(`^[0-9]{1,9}\.[0-9]{1,9}\.[0-9]{1,9}$`).MatchString(v.Version) {
		return errors.New("invalid CLI manifest version")
	}
	hash, err := hex.DecodeString(v.SHA512)
	if err != nil || len(hash) != 64 {
		return errors.New("invalid CLI manifest SHA512")
	}
	if !m.cfg.allowURL(v.URL) {
		return errors.New("untrusted CLI payload URL")
	}
	m.mu.Lock()
	m.available = &v
	m.checked = time.Now().UTC()
	m.mu.Unlock()
	return nil
}
func cliRegularExecutable(p string) bool {
	s, err := os.Lstat(p)
	return err == nil && s.Mode().IsRegular() && s.Mode()&0111 != 0
}
func (m *cliManager) binary() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current != nil && cliRegularExecutable(m.current.Path) {
		return m.current.Path
	}
	return m.cfg.base
}
func (m *cliManager) load() {
	dir, err := os.Lstat(m.cfg.dir)
	if err != nil {
		return
	}
	if !dir.IsDir() || dir.Mode()&os.ModeSymlink != 0 {
		m.lastError = "CLI update directory must not be a symlink"
		return
	}
	p := filepath.Join(m.cfg.dir, "active.json")
	st, err := os.Lstat(p)
	if err != nil {
		return
	}
	if !st.Mode().IsRegular() || st.Size() > 16384 {
		m.lastError = "invalid CLI activation state"
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var d cliDiskState
	if json.Unmarshal(data, &d) != nil {
		m.lastError = "invalid CLI activation state"
		return
	}
	decode := func(v *cliDiskVersion) *cliVersion {
		if v == nil {
			return nil
		}
		if v.File == "" {
			return &cliVersion{Version: v.Version, Path: m.cfg.base, Source: "base"}
		}
		if filepath.Base(v.File) != v.File || !strings.HasPrefix(v.File, "agy-") {
			return nil
		}
		p := filepath.Join(m.cfg.dir, v.File)
		if !cliRegularExecutable(p) {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		h := sha512.New()
		n, err := io.Copy(h, io.LimitReader(f, cliMaxExtract+1))
		if err != nil || n > cliMaxExtract || hex.EncodeToString(h.Sum(nil)) != v.BinarySHA512 {
			return nil
		}
		return &cliVersion{Version: v.Version, Path: p, Source: "updated", SHA512: v.SHA512, BinarySHA512: v.BinarySHA512}
	}
	m.current = decode(d.Current)
	m.previous = decode(d.Previous)
	if d.Current != nil && m.current == nil {
		m.lastError = "persisted CLI failed file integrity validation"
	}
}
func (m *cliManager) persist(current, previous *cliVersion) error {
	encode := func(v *cliVersion) *cliDiskVersion {
		if v == nil {
			return nil
		}
		f := ""
		if v.Source == "updated" {
			f = filepath.Base(v.Path)
		}
		return &cliDiskVersion{Version: v.Version, File: f, SHA512: v.SHA512, BinarySHA512: v.BinarySHA512}
	}
	data, _ := json.Marshal(cliDiskState{Current: encode(current), Previous: encode(previous)})
	f, err := os.CreateTemp(m.cfg.dir, ".active-")
	if err != nil {
		return errors.New("cannot stage CLI activation state")
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err == nil {
		err = ce
	}
	if err != nil {
		return errors.New("cannot save CLI activation state")
	}
	if os.Rename(name, filepath.Join(m.cfg.dir, "active.json")) != nil {
		return errors.New("cannot activate CLI state")
	}
	return nil
}

const cliMaxDownload int64 = 256 << 20

// Official 1.5.24 expands to 288 MB; cap extraction independently of compressed downloads.
const cliMaxExtract int64 = 512 << 20

func (m *cliManager) update(ctx context.Context) error {
	m.mu.Lock()
	if m.busy {
		m.mu.Unlock()
		return errors.New("CLI operation already running")
	}
	m.busy = true
	m.state = "updating"
	m.lastError = ""
	m.mu.Unlock()
	err := m.install(ctx)
	m.mu.Lock()
	m.busy = false
	if err != nil {
		m.state = "error"
		m.lastError = err.Error()
	} else {
		m.state = "idle"
	}
	m.mu.Unlock()
	return err
}
func (m *cliManager) finish(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.busy = false
	if err != nil {
		m.state = "error"
		m.lastError = err.Error()
	} else {
		m.state = "idle"
		m.lastError = ""
	}
}
func (m *cliManager) bootstrap(ctx context.Context) error {
	p := m.binary()
	if _, err := os.Stat(p); err == nil {
		_, err = cliInspect(ctx, p)
		return err
	} else if !os.IsNotExist(err) {
		return errors.New("cannot inspect existing CLI binary")
	}
	if err := m.update(ctx); err != nil {
		return errors.New("official CLI bootstrap failed: " + err.Error())
	}
	return nil
}

var officialCLIOnce sync.Once
var officialCLIInstance *cliManager

func officialCLIManager() *cliManager {
	officialCLIOnce.Do(func() {
		home := os.Getenv("HOME")
		if home == "" {
			home = "/home/acp"
		}
		base := os.Getenv("AGY_BINARY")
		if base == "" {
			base = "/usr/local/bin/agy"
		}
		dir := os.Getenv("AGY_UPDATE_DIR")
		if dir == "" {
			dir = filepath.Join(home, ".cpa-cli")
		}
		officialCLIInstance = newCLIManager(cliManagerConfig{base: base, dir: dir, onActivate: liveSessions.clearIdle})
	})
	return officialCLIInstance
}

// officialAGYBinary is used only when creating future processes; old executables are never overwritten.
func officialAGYBinary() string {
	if officialCLIInstance == nil {
		return env("AGY_BINARY", "/usr/local/bin/agy")
	}
	return officialCLIInstance.binary()
}

// bootstrapOfficialCLI runs only when startup explicitly opts in (ACP_CLI_BOOTSTRAP=true).
// It invokes only --version with an isolated HOME; account login and shell installers are never run.
func bootstrapOfficialCLI(ctx context.Context) error { return officialCLIManager().bootstrap(ctx) }

// registerOfficialCLIRoutes installs authenticated status/check/update/rollback endpoints.
func registerOfficialCLIRoutes(mux *http.ServeMux, secret string) {
	officialCLIManager().registerRoutes(mux, secret)
}
func (m *cliManager) registerRoutes(mux *http.ServeMux, secret string) {
	for _, route := range []string{"GET /admin/cli/status", "POST /admin/cli/check", "POST /admin/cli/update", "POST /admin/cli/rollback"} {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			if secret == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+secret)) != 1 {
				cliJSON(w, 401, map[string]string{"error": "Unauthorized"})
				return
			}
			m.handle(w, r)
		})
	}
}
func cliJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
func (m *cliManager) handle(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/admin/cli/status" {
		cliJSON(w, 200, m.status(r.Context()))
		return
	}
	// These operations have no user-controlled source, version, path, environment, or command parameters.
	data, err := io.ReadAll(io.LimitReader(r.Body, 1025))
	if err != nil || len(data) > 1024 {
		cliJSON(w, 400, map[string]string{"error": "expected empty JSON object"})
		return
	}
	if len(strings.TrimSpace(string(data))) > 0 {
		var fields map[string]json.RawMessage
		if json.Unmarshal(data, &fields) != nil || fields == nil || len(fields) != 0 {
			cliJSON(w, 400, map[string]string{"error": "expected empty JSON object"})
			return
		}
	}
	m.mu.Lock()
	if m.busy {
		m.mu.Unlock()
		cliJSON(w, 409, map[string]string{"error": "CLI operation already running"})
		return
	}
	if r.URL.Path == "/admin/cli/update" {
		m.busy = true
		m.state = "updating"
		m.lastError = ""
		m.mu.Unlock()
		go func() { m.finish(m.install(context.Background())) }()
		// No version subprocess on the acceptance path: response is immediate, even for slow downloads.
		cliJSON(w, 202, map[string]string{"state": "updating"})
		return
	}
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	switch r.URL.Path {
	case "/admin/cli/check":
		m.mu.Lock()
		if m.busy {
			m.mu.Unlock()
			cliJSON(w, 409, map[string]string{"error": "CLI operation already running"})
			return
		}
		m.busy = true
		m.state = "checking"
		m.mu.Unlock()
		err = m.check(ctx)
		m.finish(err)
	case "/admin/cli/rollback":
		err = m.rollback(ctx)
	default:
		cliJSON(w, 404, map[string]string{"error": "Not found"})
		return
	}
	if err != nil {
		code := 502
		if r.URL.Path == "/admin/cli/rollback" {
			code = 409
		}
		cliJSON(w, code, map[string]string{"error": err.Error()})
		return
	}
	cliJSON(w, 200, m.status(ctx))
}
func (m *cliManager) install(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	if err := m.check(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	v := *m.available
	m.mu.Unlock()
	oldPath := m.binary()
	oldVersion, err := cliInspect(ctx, oldPath)
	if err != nil {
		if _, statErr := os.Stat(oldPath); !os.IsNotExist(statErr) {
			return err
		}
	} else if cliCompare(v.Version, oldVersion) < 0 {
		return errors.New("refusing to downgrade CLI; use explicit rollback")
	} else if v.Version == oldVersion {
		return nil
	}
	if err = os.MkdirAll(m.cfg.dir, 0700); err != nil {
		return errors.New("cannot create CLI update directory")
	}
	st, err := os.Lstat(m.cfg.dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return errors.New("CLI update directory must not be a symlink")
	}
	stage, err := os.MkdirTemp(m.cfg.dir, ".staging-")
	if err != nil {
		return errors.New("cannot create CLI staging directory")
	}
	defer os.RemoveAll(stage)
	res, err := m.fetch(ctx, v.URL)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.ContentLength > m.cfg.downloadLimit {
		return errors.New("CLI payload exceeds download limit")
	}
	f, err := os.OpenFile(filepath.Join(stage, "payload"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("cannot stage CLI payload")
	}
	h := sha512.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, m.cfg.downloadLimit+1))
	closeErr := f.Close()
	if copyErr != nil || closeErr != nil {
		return errors.New("CLI payload download failed")
	}
	if n > m.cfg.downloadLimit {
		return errors.New("CLI payload exceeds download limit")
	}
	want, _ := hex.DecodeString(v.SHA512)
	if subtle.ConstantTimeCompare(want, h.Sum(nil)) != 1 {
		return errors.New("CLI payload checksum mismatch")
	}
	candidate := filepath.Join(stage, "payload")
	probe, err := os.Open(candidate)
	if err != nil {
		return errors.New("cannot inspect verified payload")
	}
	header := make([]byte, 2)
	_, _ = probe.Read(header)
	probe.Close()
	if header[0] == 0x1f && header[1] == 0x8b {
		candidate, err = cliExtract(candidate, stage)
		if err != nil {
			return err
		}
	}
	if err = os.Chmod(candidate, 0700); err != nil {
		return errors.New("cannot mark CLI executable")
	}
	actual, err := cliInspect(ctx, candidate)
	if err != nil {
		return err
	}
	if actual != v.Version {
		return errors.New("CLI --version does not match official manifest")
	}
	raw, err := os.Open(candidate)
	if err != nil {
		return errors.New("cannot read staged CLI")
	}
	binaryHash := sha512.New()
	_, err = io.Copy(binaryHash, raw)
	raw.Close()
	if err != nil {
		return errors.New("cannot hash staged CLI")
	}
	dst, err := os.CreateTemp(m.cfg.dir, "agy-")
	if err != nil {
		return errors.New("cannot reserve CLI destination")
	}
	name := dst.Name()
	dst.Close()
	defer func() {
		if name != "" {
			os.Remove(name)
		}
	}()
	if err = os.Rename(candidate, name); err != nil {
		return errors.New("cannot publish CLI executable")
	}
	next := &cliVersion{Version: actual, Path: name, Source: "updated", SHA512: v.SHA512, BinarySHA512: hex.EncodeToString(binaryHash.Sum(nil))}
	old := &cliVersion{Version: oldVersion, Path: oldPath, Source: "base"}
	m.mu.Lock()
	if m.current != nil {
		value := *m.current
		old = &value
	}
	m.mu.Unlock()
	if oldVersion == "" {
		old = nil
	}
	if err = m.persist(next, old); err != nil {
		return err
	}
	m.mu.Lock()
	m.current = next
	m.previous = old
	m.mu.Unlock()
	name = ""
	if m.cfg.onActivate != nil {
		m.cfg.onActivate()
	}
	return nil
}

// cliExtract writes one fixed filename; archive paths and links never reach the filesystem.
func cliExtract(payload, stage string) (string, error) {
	f, err := os.Open(payload)
	if err != nil {
		return "", errors.New("cannot open verified CLI archive")
	}
	defer f.Close()
	gz, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		return "", errors.New("invalid CLI gzip archive")
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, cliMaxExtract+1))
	found := false
	var total int64
	dst := filepath.Join(stage, "antigravity")
	for count := 0; ; count++ {
		if count > 4096 {
			return "", errors.New("CLI archive has too many entries")
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", errors.New("invalid CLI tar archive")
		}
		total += hdr.Size
		if hdr.Size < 0 || total > cliMaxExtract {
			return "", errors.New("CLI archive exceeds extraction limit")
		}
		if hdr.Name != "antigravity" {
			continue
		}
		if found || (hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA) || hdr.Size == 0 {
			return "", errors.New("CLI archive binary must be a unique regular file")
		}
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return "", errors.New("cannot stage extracted CLI")
		}
		_, err = io.Copy(out, tr)
		ce := out.Close()
		if err != nil || ce != nil {
			return "", errors.New("cannot extract CLI binary")
		}
		found = true
	}
	if !found {
		return "", errors.New("CLI archive does not contain antigravity")
	}
	return dst, nil
}
func (m *cliManager) rollback(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.busy {
		return errors.New("CLI operation already running")
	}
	if m.previous == nil {
		return errors.New("no previous CLI version is available")
	}
	if m.previous.Source == "updated" {
		if !cliRegularExecutable(m.previous.Path) {
			return errors.New("previous CLI must be a regular executable")
		}
		f, err := os.Open(m.previous.Path)
		if err != nil {
			return errors.New("cannot inspect previous CLI")
		}
		h := sha512.New()
		n, err := io.Copy(h, io.LimitReader(f, cliMaxExtract+1))
		f.Close()
		if err != nil || n > cliMaxExtract || hex.EncodeToString(h.Sum(nil)) != m.previous.BinarySHA512 {
			return errors.New("previous CLI failed integrity validation")
		}
	}
	v, err := cliInspect(ctx, m.previous.Path)
	if err != nil || v != m.previous.Version {
		return errors.New("previous CLI version is unavailable or invalid")
	}
	if err = m.persist(m.previous, m.current); err != nil {
		return err
	}
	m.current, m.previous = m.previous, m.current
	if m.cfg.onActivate != nil {
		m.cfg.onActivate()
	}
	m.state = "idle"
	m.lastError = ""
	return nil
}

var cliVersionRE = regexp.MustCompile(`(?:^|[^0-9])([0-9]+\.[0-9]+\.[0-9]+)(?:[^0-9.]|$)`)

type cliLimitedOutput struct{ data []byte }

func (b *cliLimitedOutput) Write(p []byte) (int, error) {
	n := len(p)
	if len(b.data) < 4096 {
		left := 4096 - len(b.data)
		if left > len(p) {
			left = len(p)
		}
		b.data = append(b.data, p[:left]...)
	}
	return n, nil
}
func cliInspect(ctx context.Context, path string) (string, error) {
	home, err := os.MkdirTemp("", "cpa-cli-version-")
	if err != nil {
		return "", errors.New("cannot create isolated CLI home")
	}
	defer os.RemoveAll(home)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	cmd.Env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "XDG_CACHE_HOME=" + filepath.Join(home, "cache"), "TMPDIR=" + home, "PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C"}
	cmd.Dir = home
	cmd.WaitDelay = time.Second
	var out cliLimitedOutput
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err = cmd.Run(); err != nil {
		return "", errors.New("CLI --version failed or timed out")
	}
	match := cliVersionRE.FindSubmatch(out.data)
	if len(match) != 2 {
		return "", errors.New("CLI returned an unrecognized version")
	}
	return string(match[1]), nil
}
func (m *cliManager) status(ctx context.Context) cliStatus {
	p := m.binary()
	version, err := cliInspect(ctx, p)
	s := cliStatus{Current: cliVersion{Version: version, Path: p, Source: "base"}, State: "idle"}
	if err != nil {
		s.Error = err.Error()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s.State = m.state
	if m.lastError != "" {
		s.Error = m.lastError
	}
	if m.current != nil && s.Current.Path == m.current.Path {
		s.Current = *m.current
	}
	if m.previous != nil {
		v := *m.previous
		s.Previous = &v
	}
	if m.available != nil {
		v := *m.available
		s.Available = &v
		s.UpdateAvailable = cliCompare(v.Version, version) > 0
	}
	s.LastChecked = m.checked
	s.CheckedAt = m.checked
	s.CurrentVersion = s.Current.Version
	if s.Available != nil {
		s.AvailableVersion = s.Available.Version
	}
	if s.Previous != nil {
		s.PreviousVersion = s.Previous.Version
	}
	return s
}
