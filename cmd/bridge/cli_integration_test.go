package main

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestCLIQuotaUsesManagedBinaryWithoutBase(t *testing.T) {
	old := officialCLIInstance
	defer func() { officialCLIInstance = old }()
	home := t.TempDir()
	binary := filepath.Join(home, "agy-managed")
	script := "#!/bin/sh\nprintf '%s' '{\"status\":\"SUCCESS\",\"num_turns\":0,\"command\":{\"name\":\"usage\",\"data\":{\"groups\":[{\"name\":\"Gemini\",\"buckets\":[]}]}}}'\n"
	if err := os.WriteFile(binary, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	officialCLIInstance = &cliManager{cfg: cliManagerConfig{base: "/missing/base"}, current: &cliVersion{Path: binary}}
	t.Setenv("AGY_BINARY", "/missing/base")
	groups, err := readOfficialQuota(context.Background(), home)
	if err != nil || len(groups) != 1 {
		t.Fatalf("managed quota path failed: %v %v", groups, err)
	}
}

func TestCLIActivationRetiresIdleProcesses(t *testing.T) {
	_, cfg := cliTestServer(t, []byte("#!/bin/sh\necho antigravity 1.3.0\n"), "1.3.0")
	var activated atomic.Int32
	cfg.onActivate = func() { activated.Add(1) }
	m := newCLIManager(cfg)
	if err := m.update(context.Background()); err != nil {
		t.Fatal(err)
	}
	if activated.Load() != 1 {
		t.Fatal("update did not retire idle processes")
	}
	if err := m.rollback(context.Background()); err != nil {
		t.Fatal(err)
	}
	if activated.Load() != 2 {
		t.Fatal("rollback did not retire idle processes")
	}
}

func TestCLIResolverUsesCurrentProcessConfigBeforeManagerStartup(t *testing.T) {
	old := officialCLIInstance
	officialCLIInstance = nil
	defer func() { officialCLIInstance = old }()
	t.Setenv("AGY_BINARY", "/first/agy")
	if got := officialAGYBinary(); got != "/first/agy" {
		t.Fatalf("got %s", got)
	}
	t.Setenv("AGY_BINARY", "/second/agy")
	if got := officialAGYBinary(); got != "/second/agy" {
		t.Fatalf("resolver froze pre-start config: %s", got)
	}
}
