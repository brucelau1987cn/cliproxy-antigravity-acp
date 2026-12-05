package main

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelPolicyChecksConvertedChatModelBeforeExecution(t *testing.T) {
	fixture(t)
	resetGlobalModelPolicy(t)
	t.Setenv("ACP_SESSION_REUSE", "1")
	defer liveSessions.closeAll()
	for _, tc := range []struct {
		name, keys, denied string
		status             int
	}{
		{"lowercase first final model blocked", `"model":"antigravity-acp/gemini-3.8-flash","MODEL":"antigravity-acp/gemini-4-argon"`, "gemini-3.8-flash", 403},
		{"uppercase first requested model blocked", `"MODEL":"antigravity-acp/gemini-4-argon","model":"antigravity-acp/gemini-3.8-flash"`, "gemini-3.8-flash", 403},
		{"lowercase first requested model blocked", `"model":"antigravity-acp/gemini-3.8-flash","MODEL":"antigravity-acp/gemini-4-argon"`, "gemini-4-argon", 403},
		{"uppercase first final model allowed", `"MODEL":"antigravity-acp/gemini-4-argon","model":"antigravity-acp/gemini-3.8-flash"`, "gemini-4-argon", 200},
	} {
		for _, mode := range []string{"all", "allowlist"} {
			for _, path := range []string{"agent", "agent cached", "plain cached"} {
				t.Run(tc.name+"/"+mode+"/"+path, func(t *testing.T) {
					allowed := "gemini-4-argon"
					if tc.denied == allowed {
						allowed = "gemini-3.8-flash"
					}
					policy := fmt.Sprintf(`{"mode":%q,"allowlist":[%q],"denylist":[]}`, mode, allowed)
					if mode == "all" {
						policy = fmt.Sprintf(`{"mode":"all","allowlist":[],"denylist":[%q]}`, tc.denied)
					}
					if err := modelPolicies.save([]byte(policy)); err != nil {
						t.Fatal(err)
					}
					// A blocked request must return policy denial without even attempting
					// to launch ACP, not a process-start error from this missing binary.
					if tc.status == 403 {
						t.Setenv("AGY_BINARY", "/does-not-exist")
					}
					tools := `,"tools":[]`
					if path == "plain cached" {
						tools = ""
					}
					raw := `{` + tc.keys + `,"messages":[{"role":"user","content":"hi"}]` + tools + `}`
					r := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(raw))
					if path != "agent" {
						r.Header.Set("X-ACP-Caller-Scope", t.Name())
					}
					before := liveSessions.stats()
					w := httptest.NewRecorder()
					chat(w, r)
					if w.Code != tc.status {
						t.Fatalf("got %d %s; want %d", w.Code, w.Body.String(), tc.status)
					}
					if tc.status == 403 {
						if !strings.Contains(w.Body.String(), "Model is blocked by model policy") {
							t.Fatal("missing policy denial", w.Body.String())
						}
						if fmt.Sprint(before) != fmt.Sprint(liveSessions.stats()) || w.Header().Get("X-ACP-Session-Cache") != "" {
							t.Fatal("blocked model reached session cache")
						}
					}
				})
			}
		}
	}
}
