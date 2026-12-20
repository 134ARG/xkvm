package kvm

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestInstallerRestartRequiresConfiguredTarget(t *testing.T) {
	terminated := exec.Command("sh", "-c", "kill -TERM $$").Run()
	failed := exec.Command("sh", "-c", "exit 1").Run()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if installerRestartedService(terminated, "0.2.5") {
		t.Fatal("missing dpkg-query must not mask an error")
	}
	if err := os.WriteFile(filepath.Join(dir, "dpkg-query"), []byte("#!/bin/sh\necho \"$PKG_STATE\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		err   error
		state string
		want  bool
	}{
		{terminated, "installed 0.2.5 arm64", true},
		{terminated, "unpacked 0.2.5 arm64", false},
		{terminated, "installed 0.2.4 arm64", false},
		{terminated, "installed 0.2.5 amd64", false},
		{failed, "installed 0.2.5 arm64", false},
	} {
		t.Setenv("PKG_STATE", tc.state)
		if got := installerRestartedService(tc.err, "0.2.5"); got != tc.want {
			t.Errorf("%v / %s: got %v, want %v", tc.err, tc.state, got, tc.want)
		}
	}
}

func TestBackendUpdateSingleFlight(t *testing.T) {
	var u backendUpdater
	var winners atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := u.begin(); err == nil {
				winners.Add(1)
			}
		}()
	}
	wg.Wait()
	if winners.Load() != 1 || u.snapshot().Phase != "checking" {
		t.Fatalf("got %d updates", winners.Load())
	}
	u.finish()
	if u.snapshot().Phase != "" {
		t.Fatal("stale status")
	}
}

func TestBackendUpdateCancellation(t *testing.T) {
	var u backendUpdater
	ctx, err := u.begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := u.publish(ctx, backendUpdateStatus{Phase: "verifying"}); err != nil {
		t.Fatal(err)
	}
	u.cancelDownload()
	installing := backendUpdateStatus{Phase: "installing"}
	if !errors.Is(u.publish(ctx, installing), context.Canceled) {
		t.Fatal("canceled update entered installer")
	}
	if _, err := u.begin(); err == nil {
		t.Fatal("duplicate before cleanup")
	}
	u.finish()
	ctx, err = u.begin()
	if err != nil {
		t.Fatal(err)
	}
	defer u.finish()
	if err := u.publish(ctx, installing); err != nil {
		t.Fatal(err)
	}
	u.cancelDownload()
	if ctx.Err() != nil || u.snapshot() != installing {
		t.Fatal("canceled during installation")
	}
	if _, err := u.begin(); err == nil {
		t.Fatal("duplicate during installation")
	}
}
