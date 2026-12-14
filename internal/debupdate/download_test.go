package debupdate

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const content = "firstsecond"

func testAsset(t *testing.T, handler http.HandlerFunc) (Asset, string) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return Asset{URL: srv.URL, Size: int64(len(content)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(content)))}, filepath.Join(t.TempDir(), "test.deb")
}

func expectFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Fatalf("read %s: %q, %v", path, got, err)
	}
}

func ignore(int64, int) {}

func TestMovingDownloadOutlivesClientTimeout(t *testing.T) {
	old := http.DefaultClient.Timeout
	http.DefaultClient.Timeout = 30 * time.Millisecond
	defer func() { http.DefaultClient.Timeout = old }()
	a, path := testAsset(t, func(w http.ResponseWriter, r *http.Request) {
		for i := range len(content) {
			_, _ = w.Write([]byte(content[i : i+1]))
			w.(http.Flusher).Flush()
			time.Sleep(30 * time.Millisecond)
		}
	})
	var done int64
	err := a.download(t.Context(), path, func(n int64, attempt int) {
		if attempt != 1 || n < done {
			t.Errorf("unexpected progress %d in %d", n, attempt)
		}
		done = n
	}, 200*time.Millisecond, 0)
	if err != nil || done != a.Size {
		t.Fatalf("progress %d: %v", done, err)
	}
	expectFile(t, path, content)
}

func TestRetryAndRange(t *testing.T) {
	for _, mode := range []string{"resume", "ignore", "wrong-range", "rejected", "bad-prefix", "stall", "redirect"} {
		t.Run(mode, func(t *testing.T) {
			var requests atomic.Int32
			a, path := testAsset(t, func(w http.ResponseWriter, r *http.Request) {
				if mode == "redirect" && r.URL.Path == "/" {
					http.Redirect(w, r, "/asset", http.StatusFound)
					return
				}
				if r.Header.Get("Accept-Encoding") != "identity" {
					t.Error("unexpected encoding")
				}
				offset := r.Header.Get("Range")
				switch requests.Add(1) {
				case 1:
					if offset != "" {
						t.Errorf("unexpected range %q", offset)
					}
					w.Header().Set("Content-Length", fmt.Sprint(len(content)))
					prefix := "first"
					if mode == "bad-prefix" {
						prefix = "broke"
					}
					_, _ = w.Write([]byte(prefix))
					w.(http.Flusher).Flush()
					if mode == "stall" {
						<-r.Context().Done()
					}
					return
				case 2:
					if offset != "bytes=5-" {
						t.Errorf("range=%q", offset)
					}
					switch mode {
					case "ignore":
						_, _ = w.Write([]byte(content))
					case "rejected":
						w.WriteHeader(416)
					case "wrong-range":
						w.Header().Set("Content-Range", "bytes 4-10/11")
						w.WriteHeader(206)
						_, _ = w.Write([]byte("tsecond"))
					default:
						w.Header().Set("Content-Range", "bytes 5-10/11")
						w.WriteHeader(206)
						_, _ = w.Write([]byte("second"))
					}
				default:
					if offset != "" {
						t.Errorf("expected clean retry, got %q", offset)
					}
					_, _ = w.Write([]byte(content))
				}
			})
			var offsets []int64
			var last int
			err := a.download(t.Context(), path, func(n int64, attempt int) {
				if attempt != last {
					offsets = append(offsets, n)
					last = attempt
				}
			}, 250*time.Millisecond, time.Millisecond)
			if err != nil {
				t.Fatal(err)
			}
			if len(offsets) < 2 || offsets[1] != 5 {
				t.Fatalf("offsets %v", offsets)
			}
			expectFile(t, path, content)
		})
	}
}

func TestCancelAndResumeLater(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var n atomic.Int32
	a, path := testAsset(t, func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			_, _ = w.Write([]byte("first"))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if r.Header.Get("Range") != "bytes=5-" {
			t.Error("missing range")
		}
		w.Header().Set("Content-Range", "bytes 5-10/11")
		w.WriteHeader(206)
		_, _ = w.Write([]byte("second"))
	})
	err := a.Download(ctx, path, func(n int64, _ int) {
		if n == 5 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || n.Load() != 1 {
		t.Fatalf("cancel: %v, attempts=%d", err, n.Load())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("partial download published")
	}
	if err := a.Download(t.Context(), path, ignore); err != nil {
		t.Fatal(err)
	}
	expectFile(t, path, content)
}

func TestRetryBackoffIsCancelable(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	started := make(chan struct{}, 1)
	a, path := testAsset(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.(http.Flusher).Flush()
		started <- struct{}{}
	})
	go func() { done <- a.download(ctx, path, ignore, time.Second, time.Minute) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("download not started")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel blocked by backoff")
	}
}

func TestDifferentAssetCannotReusePartial(t *testing.T) {
	a, path := testAsset(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "" {
			t.Error("used another release's bytes")
		}
		_, _ = w.Write([]byte(content))
	})
	if err := os.WriteFile(path+"."+strings.Repeat("0", 64)+".part", []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := a.Download(t.Context(), path, ignore); err != nil {
		t.Fatal(err)
	}
	expectFile(t, path, content)
}

func TestFailureDoesNotReplacePackage(t *testing.T) {
	for _, tc := range []struct {
		mode      string
		attempts  int
		integrity bool
	}{
		{"not-found", 1, false}, {"busy", 3, false}, {"server", 3, false}, {"stalled-headers", 3, false},
		{"wrong-hash", 1, true}, {"oversize", 1, true}, {"short", 3, true}, {"bad-metadata", 0, true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			var n atomic.Int32
			a, path := testAsset(t, func(w http.ResponseWriter, r *http.Request) {
				n.Add(1)
				switch tc.mode {
				case "not-found":
					w.WriteHeader(404)
				case "busy":
					w.WriteHeader(429)
				case "server":
					w.WriteHeader(502)
				case "stalled-headers":
					<-r.Context().Done()
				case "short":
					_, _ = w.Write([]byte("short"))
				case "oversize":
					w.(http.Flusher).Flush()
					_, _ = w.Write([]byte(content + "extra"))
				case "wrong-hash":
					_, _ = w.Write([]byte(strings.ToUpper(content)))
				}
			})
			if tc.mode == "bad-metadata" {
				a.Digest = ""
			}
			if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
				t.Fatal(err)
			}
			err := a.download(t.Context(), path, ignore, 200*time.Millisecond, time.Millisecond)
			if err == nil || errors.Is(err, ErrIntegrity) != tc.integrity || int(n.Load()) != tc.attempts {
				t.Fatalf("error=%v requests=%d", err, n.Load())
			}
			if tc.mode == "stalled-headers" && !strings.Contains(err.Error(), "stalled") {
				t.Errorf("error=%v", err)
			}
			expectFile(t, path, "existing")
		})
	}
}

func TestVerifyPackage(t *testing.T) {
	if _, err := exec.LookPath("dpkg-deb"); err != nil {
		t.Skip("dpkg-deb not installed")
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	if err := os.MkdirAll(filepath.Join(root, "DEBIAN"), 0755); err != nil {
		t.Fatal(err)
	}
	control := "Package: xkvm\nVersion: 0.2.4\nArchitecture: arm64\nMaintainer: Test <test@example.com>\nDescription: test\n"
	if err := os.WriteFile(filepath.Join(root, "DEBIAN/control"), []byte(control), 0644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "test.deb")
	if b, err := exec.Command("dpkg-deb", "--build", root, path).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	if err := VerifyPackage(t.Context(), path, "0.2.4"); err != nil {
		t.Fatal(err)
	}
	if err := VerifyPackage(t.Context(), path, "0.2.5"); err == nil {
		t.Fatal("accepted different version")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, info.Size()-48); err != nil {
		t.Fatal(err)
	}
	if err := VerifyPackage(t.Context(), path, "0.2.4"); err == nil {
		t.Fatal("accepted truncated data archive")
	}
}
