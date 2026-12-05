package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

const modelPolicyLimit = 16 << 10

var geminiModelID = regexp.MustCompile(`^gemini-[A-Za-z0-9][A-Za-z0-9._-]{0,151}$`)

type modelPolicy struct {
	Mode      string   `json:"mode"`
	Allowlist []string `json:"allowlist"`
	Denylist  []string `json:"denylist"`
}
type modelPolicyStore struct {
	sync.RWMutex
	path    string
	policy  modelPolicy
	invalid bool
}

var modelPolicies modelPolicyStore

// Model IDs are exact case-sensitive ACP identifiers. Only the known provider
// prefix is removed; slashes, control characters and other providers are rejected.
func normalizePolicyID(id string) (string, error) {
	id = strings.TrimPrefix(id, "antigravity-acp/")
	if !geminiModelID.MatchString(id) {
		return "", errors.New("Use a Gemini model ID or antigravity-acp/ Gemini ID")
	}
	return id, nil
}
func decodeModelPolicy(raw []byte) (modelPolicy, error) {
	var policy modelPolicy
	bad := func() (modelPolicy, error) {
		return policy, &httpError{400, "Invalid model policy: mode must be all or allowlist; lists must contain valid Gemini IDs (up to 100 each)"}
	}
	if len(raw) > modelPolicyLimit {
		return policy, &httpError{413, "Model policy is too large"}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&policy) != nil || decoder.Decode(new(any)) != io.EOF || (policy.Mode != "all" && policy.Mode != "allowlist") || policy.Allowlist == nil || policy.Denylist == nil {
		return bad()
	}
	for _, list := range []*[]string{&policy.Allowlist, &policy.Denylist} {
		if len(*list) > 100 {
			return bad()
		}
		normalized := []string{}
		seen := map[string]bool{}
		for _, id := range *list {
			if strings.IndexFunc(id, unicode.IsControl) >= 0 {
				return bad()
			}
			id, err := normalizePolicyID(strings.TrimSpace(id))
			if err != nil {
				return bad()
			}
			if !seen[id] {
				normalized = append(normalized, id)
				seen[id] = true
			}
		}
		*list = normalized
	}
	return policy, nil
}
func (s *modelPolicyStore) load(home string) error {
	s.Lock()
	defer s.Unlock()
	s.path = filepath.Join(home, ".cpa-model-policy.json")
	s.policy = modelPolicy{Mode: "all", Allowlist: []string{}, Denylist: []string{}}
	s.invalid = false
	info, err := os.Lstat(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		s.invalid = true
		return err
	}
	if !info.Mode().IsRegular() {
		s.invalid = true
		return errors.New("Model policy must be a regular file")
	}
	f, err := os.Open(s.path)
	if err != nil {
		s.invalid = true
		return err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, modelPolicyLimit+1))
	if err == nil {
		s.policy, err = decodeModelPolicy(raw)
	}
	s.invalid = err != nil
	return err
}
func (s *modelPolicyStore) save(raw []byte) error {
	policy, err := decodeModelPolicy(raw)
	if err != nil {
		return err
	}
	s.Lock()
	defer s.Unlock()
	if s.path == "" {
		return errors.New("Model policy storage is unavailable")
	}
	raw, err = json.Marshal(policy)
	if err != nil {
		return err
	}
	// Unique temporary files and the lock keep concurrent saves whole. Readers see
	// either the old or the new policy, never partial JSON.
	f, err := os.CreateTemp(filepath.Dir(s.path), ".cpa-model-policy-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(raw); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), s.path); err != nil {
		return err
	}
	s.policy = policy
	s.invalid = false
	return nil
}
func checkRequestedModelPolicy(raw []byte) error {
	var body struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return &httpError{400, "Invalid request JSON"}
	}
	return modelPolicies.check(body.Model)
}
func handleModelPolicy(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, modelPolicyLimit))
		if err != nil {
			sendError(w, &httpError{413, "Model policy is too large"})
			return
		}
		if err = modelPolicies.save(raw); err != nil {
			sendError(w, err)
			return
		}
	}
	modelPolicies.RLock()
	invalid := modelPolicies.invalid
	modelPolicies.RUnlock()
	sendJSON(w, 200, object{"policy": modelPolicies.snapshot(), "invalid": invalid})
}

func (s *modelPolicyStore) snapshot() modelPolicy {
	s.RLock()
	defer s.RUnlock()
	policy := s.policy
	policy.Allowlist = append([]string{}, policy.Allowlist...)
	policy.Denylist = append([]string{}, policy.Denylist...)
	return policy
}
func (s *modelPolicyStore) check(id string) error {
	id, err := normalizePolicyID(id)
	if err != nil {
		return &httpError{400, err.Error()}
	}
	s.RLock()
	defer s.RUnlock()
	if s.invalid {
		return &httpError{503, "Model policy is unavailable; requests are blocked"}
	}
	for _, denied := range s.policy.Denylist {
		if denied == id {
			return &httpError{403, "Model is blocked by model policy"}
		}
	}
	if s.policy.Mode == "allowlist" {
		for _, allowed := range s.policy.Allowlist {
			if allowed == id {
				return nil
			}
		}
		return &httpError{403, "Model is blocked by model policy"}
	}
	return nil
}
