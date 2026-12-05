package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestHealthcheckAuthenticated(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("test-internal-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" || r.Header.Get("Authorization") != "Bearer test-internal-token" {
			t.Error("missing authentication")
		}
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer s.Close()
	if err := check(s.URL, token); err != nil {
		t.Fatal(err)
	}
}

func TestHealthcheckRejectsError(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	os.WriteFile(token, []byte("token"), 0600)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }))
	defer s.Close()
	if check(s.URL, token) == nil {
		t.Fatal("expected health error")
	}
}
