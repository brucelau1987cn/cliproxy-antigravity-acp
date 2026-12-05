package main

import (
	"context"
	"sync/atomic"
	"testing"
)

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
