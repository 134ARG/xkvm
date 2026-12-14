package kvm

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
)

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
