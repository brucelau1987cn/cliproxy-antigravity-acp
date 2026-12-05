package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func resetGlobalModelPolicy(t *testing.T) {
	t.Helper()
	if err := modelPolicies.load(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := modelPolicies.load(t.TempDir()); err != nil {
			t.Error(err)
		}
	})
}
func TestModelPolicyBlocksRequestsBeforeProcessStart(t *testing.T) {
	resetGlobalModelPolicy(t)
	t.Setenv("AGY_BINARY", "/does-not-exist")
	if err := modelPolicies.save([]byte(`{"mode":"all","allowlist":[],"denylist":["gemini-3.8-flash"]}`)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		handler    http.HandlerFunc
	}{
		{"chat", `{"model":"antigravity-acp/gemini-3.8-flash","messages":[{"role":"user","content":"hi"}]}`, chat},
		{"chat tools", `{"model":"antigravity-acp/gemini-3.8-flash","messages":[{"role":"user","content":"hi"}],"tools":[{"type":"function","function":{"name":"lookup","parameters":{"type":"object"}}}]}`, chat},
		{"responses", `{"model":"antigravity-acp/gemini-3.8-flash","input":"hi"}`, responses},
		{"responses tools", `{"model":"antigravity-acp/gemini-3.8-flash","input":"hi","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}`, responses},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, cached := range []bool{false, true} {
				r := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
				if cached {
					r.Header.Set("X-ACP-Caller-Scope", "policy")
				}
				w := httptest.NewRecorder()
				tc.handler(w, r)
				if w.Code != 403 {
					t.Fatalf("cached=%v got %d %s", cached, w.Code, w.Body.String())
				}
			}
		})
	}
}
func TestModelPolicyCatalogIntersectionAndUnfilteredAdmin(t *testing.T) {
	fixture(t)
	resetGlobalModelPolicy(t)
	if err := modelPolicies.save([]byte(`{"mode":"allowlist","allowlist":["gemini-4-argon","gemini-not-yet-released"],"denylist":[]}`)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		handler http.HandlerFunc
		count   int
	}{{modelList, 1}, {adminModelCatalog, 4}} {
		w := httptest.NewRecorder()
		tc.handler(w, httptest.NewRequest("GET", "/", nil))
		var list struct{ Data []object }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Data) != tc.count {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		for _, m := range list.Data {
			if m["id"] == "antigravity-acp/gemini-not-yet-released" {
				t.Fatal("invented unavailable model")
			}
		}
	}
}
func TestModelPolicyBlocksPreviouslyCachedSession(t *testing.T) {
	fixture(t)
	resetGlobalModelPolicy(t)
	defer liveSessions.closeAll()
	messages := []object{{"role": "user", "content": "one"}}
	body := object{"model": "antigravity-acp/gemini-3.8-flash", "messages": messages}
	first := cachedChat(t, "policy-cache", body)
	reply := chatReply(t, first)
	if err := modelPolicies.save([]byte(`{"mode":"allowlist","allowlist":[],"denylist":[]}`)); err != nil {
		t.Fatal(err)
	}
	body["messages"] = append(messages, reply, object{"role": "user", "content": "two"})
	w := cachedChat(t, "policy-cache", body)
	if w.Code != 403 || w.Header().Get("X-ACP-Session-Cache") == "hit" {
		t.Fatalf("blocked cache reused: %d %s", w.Code, w.Body.String())
	}
}

func TestModelPolicyToolCacheBlocked(t *testing.T) {
	fixture(t)
	resetGlobalModelPolicy(t)
	defer liveSessions.closeAll()
	for _, endpoint := range []string{"chat", "responses"} {
		t.Run(endpoint, func(t *testing.T) {
			if err := modelPolicies.save([]byte(`{"mode":"all","allowlist":[],"denylist":[]}`)); err != nil {
				t.Fatal(err)
			}
			input := []object{{"role": "user", "content": "__REUSE_TOOL__"}}
			body := object{"model": "antigravity-acp/gemini-3.8-flash"}
			run := func() *httptest.ResponseRecorder {
				raw, _ := json.Marshal(body)
				r := httptest.NewRequest("POST", "/", strings.NewReader(string(raw)))
				r.Header.Set("X-ACP-Caller-Scope", "policy-tool-"+endpoint)
				w := httptest.NewRecorder()
				if endpoint == "chat" {
					chat(w, r)
				} else {
					responses(w, r)
				}
				return w
			}
			if endpoint == "chat" {
				body["messages"] = input
				body["tools"] = []object{{"type": "function", "function": object{"name": "lookup", "parameters": object{"type": "object"}}}}
				reply := chatReply(t, run())
				calls := reply["tool_calls"].([]any)
				body["messages"] = append(input, reply, object{"role": "tool", "tool_call_id": calls[0].(map[string]any)["id"], "content": "RESULT"})
			} else {
				body["input"] = input
				body["tools"] = []object{{"type": "function", "name": "lookup", "parameters": object{"type": "object"}}}
				first := run()
				var result struct{ Output []object }
				if first.Code != 200 || json.Unmarshal(first.Body.Bytes(), &result) != nil || len(result.Output) != 1 {
					t.Fatal(first.Code, first.Body.String())
				}
				output := result.Output[0]
				body["input"] = append(input, output, object{"type": "function_call_output", "call_id": output["call_id"], "output": "RESULT"})
			}
			if err := modelPolicies.save([]byte(`{"mode":"all","allowlist":[],"denylist":["gemini-3.8-flash"]}`)); err != nil {
				t.Fatal(err)
			}
			blocked := run()
			if blocked.Code != 403 || blocked.Header().Get("X-ACP-Session-Cache") == "hit" {
				t.Fatal("pending tool session bypassed policy", blocked.Code, blocked.Body.String())
			}
		})
	}
}

func TestModelPolicyNormalizationAndDenyWins(t *testing.T) {
	s := &modelPolicyStore{}
	if err := s.load(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := s.save([]byte(`{"mode":"allowlist","allowlist":[" antigravity-acp/gemini-4-argon ","gemini-future-2029"],"denylist":["gemini-4-argon"]}`)); err != nil {
		t.Fatal(err)
	}
	if s.check("antigravity-acp/gemini-4-argon") == nil {
		t.Fatal("denylist must win")
	}
	if err := s.check("gemini-future-2029"); err != nil {
		t.Fatal("future valid Gemini IDs must be storable", err)
	}
	for _, id := range []string{"claude-test", "antigravity-acp/claude-test", "gemini/../../x", "gemini", "geminievil", "gemini-x\n", "antigravity-acp/antigravity-acp/gemini-x"} {
		if s.check(id) == nil {
			t.Fatal("enabled invalid model", id)
		}
	}
	if err := s.check("gemini-4-argon"); err == nil {
		t.Fatal("denied raw alias")
	}
	if s.snapshot().Allowlist[0] != "gemini-4-argon" {
		t.Fatal("IDs not normalized")
	}
}

func TestModelPolicyRejectsControlCharactersInEntries(t *testing.T) {
	s := &modelPolicyStore{}
	if err := s.load(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"gemini-x\n", "\tgemini-x", "gemini-x\x00"} {
		raw, _ := json.Marshal(modelPolicy{Mode: "all", Allowlist: []string{}, Denylist: []string{id}})
		if s.save(raw) == nil {
			t.Fatalf("accepted control character in ID %q", id)
		}
	}
}

func TestModelPolicyRejectsInvalidInputWithoutReplacingPolicy(t *testing.T) {
	s := &modelPolicyStore{}
	if err := s.load(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{}`, `null`, `{"mode":"other"}`, `{"mode":"all","allowlist":["claude-x"],"denylist":[]}`, `{ "mode":"all","allowlist":[],"denylist":["gemini-x/path"]}`, `{ "mode":"all","allowlist":[],"denylist":["antigravity-acp/antigravity-acp/gemini-x"]}`, `{ "mode":"all","allowlist":[],"denylist":[],"extra":true}`, `{ "mode":"all","allowlist":[],"denylist":[]} {}`, `{"mode":"all","allowlist":["claude-x"]}`, `{"mode":"all","denylist":["gemini-x/path"]}`, `{"mode":"all","extra":true}`, `{"mode":"all"} {}`, `{"mode":"all","allowlist":null}`, strings.Repeat(" ", modelPolicyLimit+1)} {
		if s.save([]byte(raw)) == nil {
			t.Fatalf("accepted invalid input %q", raw[:min(len(raw), 120)])
		}
	}
	if err := s.check("gemini-4-argon"); err != nil {
		t.Fatal("invalid save replaced policy", err)
	}
}

func TestModelPolicyPersistenceAtomicAndFailClosed(t *testing.T) {
	home := t.TempDir()
	s := &modelPolicyStore{}
	if err := s.load(home); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.save([]byte(`{"mode":"all","allowlist":[],"denylist":["gemini-4-argon"]}`)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	again := &modelPolicyStore{}
	if err := again.load(home); err != nil {
		t.Fatal(err)
	}
	if again.check("gemini-4-argon") == nil {
		t.Fatal("persisted deny missing")
	}
	stat, err := os.Stat(filepath.Join(home, ".cpa-model-policy.json"))
	if err != nil || stat.Mode().Perm() != 0600 {
		t.Fatal("unsafe permissions", stat, err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 1 {
		t.Fatal("temporary files leaked", entries, err)
	}
	if err := os.WriteFile(s.path, []byte(`{"mode":"typo"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if again.load(home) == nil {
		t.Fatal("corrupt policy accepted")
	}
	if again.check("gemini-4-hydrogen") == nil {
		t.Fatal("corrupt policy failed open")
	}
	if err := again.save([]byte(`{"mode":"all","allowlist":[],"denylist":[]}`)); err != nil {
		t.Fatal(err)
	}
	if err := again.check("gemini-4-hydrogen"); err != nil {
		t.Fatal("admin cannot repair", err)
	}
}

func TestModelPolicyStorageRemainsInBaseHomeAfterAccountSwitch(t *testing.T) {
	fixture(t)
	resetGlobalModelPolicy(t)
	home := filepath.Dir(modelPolicies.path)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m, err := newAccountManager(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := accountRequest(t, m, "oauth/start", object{"label": "policy account"}); status != 200 {
		t.Fatal(status)
	}
	pending := waitLogin(t, m, "waiting")
	if status, _ := accountRequest(t, m, "oauth/complete", object{"id": pending["id"], "code": "http://localhost/?code=fixture-code&state=fixture-state"}); status != 200 {
		t.Fatal(status)
	}
	completed := waitLogin(t, m, "completed")
	if status, _ := accountRequest(t, m, "accounts/select", object{"id": completed["account_id"]}); status != 200 {
		t.Fatal(status)
	}
	if m.selectedHome() == home {
		t.Fatal("account did not switch")
	}
	if err := modelPolicies.save([]byte(`{"mode":"all","allowlist":[],"denylist":["gemini-4-argon"]}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(m.selectedHome(), ".cpa-model-policy.json")); !os.IsNotExist(err) {
		t.Fatal("policy saved under selected account", err)
	}
	restored := &modelPolicyStore{}
	if err := restored.load(home); err != nil {
		t.Fatal(err)
	}
	if restored.check("gemini-4-argon") == nil {
		t.Fatal("base-home policy not restored")
	}
}

func TestModelPolicyDanglingPolicyFileFailsClosed(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, ".cpa-model-policy.json")
	if err := os.Symlink(filepath.Join(home, "missing"), path); err != nil {
		t.Fatal(err)
	}
	s := &modelPolicyStore{}
	if s.load(home) == nil {
		t.Fatal("dangling policy symlink treated as absent")
	}
	if s.check("gemini-4-argon") == nil {
		t.Fatal("dangling policy failed open")
	}
}

func TestModelPolicyCorruptFileBlocksHTTPButAdminCanRepair(t *testing.T) {
	resetGlobalModelPolicy(t)
	if err := os.WriteFile(modelPolicies.path, []byte(`not JSON`), 0600); err != nil {
		t.Fatal(err)
	}
	if modelPolicies.load(filepath.Dir(modelPolicies.path)) == nil {
		t.Fatal("corrupt file accepted")
	}
	t.Setenv("AGY_BINARY", "/does-not-exist")
	w := httptest.NewRecorder()
	chat(w, httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(`{"model":"antigravity-acp/gemini-4-argon","messages":[{"role":"user","content":"hi"}]}`)))
	if w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	admin := httptest.NewRecorder()
	handleModelPolicy(admin, httptest.NewRequest("GET", "/admin/model-policy", nil))
	if !strings.Contains(admin.Body.String(), `"invalid":true`) {
		t.Fatal(admin.Body.String())
	}
}
func TestModelPolicySnapshotDoesNotAliasState(t *testing.T) {
	s := &modelPolicyStore{}
	if err := s.load(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := s.save([]byte(`{"mode":"all","allowlist":[],"denylist":["gemini-4-argon"]}`)); err != nil {
		t.Fatal(err)
	}
	snapshot := s.snapshot()
	snapshot.Denylist[0] = "gemini-other"
	if s.check("gemini-4-argon") == nil {
		t.Fatal("snapshot mutated policy")
	}
}

func TestModelPolicyAdminSaveReadAndSizeLimit(t *testing.T) {
	resetGlobalModelPolicy(t)
	raw := `{"mode":"allowlist","allowlist":["antigravity-acp/gemini-4-argon"],"denylist":[]}`
	w := httptest.NewRecorder()
	handleModelPolicy(w, httptest.NewRequest("POST", "/admin/model-policy", strings.NewReader(raw)))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	get := httptest.NewRecorder()
	handleModelPolicy(get, httptest.NewRequest("GET", "/admin/model-policy", nil))
	if get.Body.String() != w.Body.String() {
		t.Fatal("save did not persist", get.Body.String(), w.Body.String())
	}
	huge := httptest.NewRecorder()
	handleModelPolicy(huge, httptest.NewRequest("POST", "/admin/model-policy", strings.NewReader(strings.Repeat("x", modelPolicyLimit+1))))
	if huge.Code != 413 {
		t.Fatal(huge.Code, huge.Body.String())
	}
}
func TestModelPolicySaveFailureKeepsCurrentPolicy(t *testing.T) {
	s := &modelPolicyStore{}
	if err := s.load(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	s.path = filepath.Join(t.TempDir(), "missing", "policy.json")
	if s.save([]byte(`{"mode":"allowlist","allowlist":[],"denylist":[]}`)) == nil {
		t.Fatal("write unexpectedly succeeded")
	}
	if s.check("gemini-4-argon") != nil {
		t.Fatal("failed save changed live policy")
	}
}

func TestModelPolicyDefaultsAndExplicitEmptyAllowlist(t *testing.T) {
	store := &modelPolicyStore{}
	if err := store.load(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := store.check("antigravity-acp/gemini-4-argon"); err != nil {
		t.Fatal(err)
	}
	if err := store.save([]byte(`{"mode":"allowlist","allowlist":[],"denylist":[]}`)); err != nil {
		t.Fatal(err)
	}
	if err := store.check("gemini-4-argon"); err == nil {
		t.Fatal("empty explicit allowlist must block every model")
	}
}
