// Package debupdate stages an XKVM release asset without touching the running service.
package debupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

func (a Asset) Valid() bool {
	digest, ok := strings.CutPrefix(a.Digest, "sha256:")
	_, err := hex.DecodeString(digest)
	return a.URL != "" && a.Size > 0 && ok && len(digest) == sha256.Size*2 && err == nil
}

const maxAttempts = 3

// The application sets a one-minute total timeout on http.DefaultClient.
// Use the same default transport (including root CAs), but no wall-clock limit.
func (a Asset) Download(ctx context.Context, dest string, progress func(int64, int)) error {
	return a.download(ctx, dest, progress, 60*time.Second, time.Second)
}

var ErrIntegrity = errors.New("package integrity check failed")

func (a Asset) download(ctx context.Context, dest string, progress func(int64, int), stall, backoff time.Duration) error {
	if !a.Valid() {
		return fmt.Errorf("%w: missing or invalid release size or SHA-256", ErrIntegrity)
	}
	// A re-upload at the same URL must not inherit a different asset's prefix.
	digest := strings.ToLower(strings.TrimPrefix(a.Digest, "sha256:"))
	part := dest + "." + digest + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	err = a.fetch(ctx, f, digest, progress, stall, backoff)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return os.Rename(part, dest)
}

func (a Asset) fetch(ctx context.Context, f *os.File, digest string, progress func(int64, int), stall, backoff time.Duration) error {
	client := &http.Client{}
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		offset, err := f.Seek(0, io.SeekEnd)
		if err != nil {
			return err
		}
		if offset > a.Size {
			if err := reset(f); err != nil {
				return err
			}
			offset = 0
		}
		report := func(n int64) { progress(n, attempt) }
		report(offset)
		var retry bool
		if offset < a.Size {
			retry, err = a.transfer(ctx, client, f, offset, report, stall)
		}
		if err == nil {
			if _, err := f.Seek(0, io.SeekStart); err != nil {
				return err
			}
			h := sha256.New()
			n, errRead := io.Copy(h, f)
			if errRead != nil {
				return errRead
			}
			if n == a.Size && hex.EncodeToString(h.Sum(nil)) == digest {
				return nil
			}
			if err := reset(f); err != nil {
				return err
			}
			// A partial left by an interrupted transfer may itself be corrupt.
			retry = offset > 0
			err = fmt.Errorf("%w: SHA-256 or size mismatch", ErrIntegrity)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !retry || attempt == maxAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(backoff << (attempt - 1)):
		}
	}
}

func reset(f *os.File) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err := f.Seek(0, io.SeekStart)
	return err
}

// transfer returns whether it is useful to retry. The idle deadline starts
// before connecting, so it also covers redirects and waiting for headers.
func (a Asset) transfer(parent context.Context, client *http.Client, f *os.File, offset int64, report func(int64), idle time.Duration) (retry bool, err error) {
	ctx, cancel := context.WithCancelCause(parent)
	timeout := fmt.Errorf("download stalled (no data for %s)", idle)
	timer := time.AfterFunc(idle, func() { cancel(timeout) })
	defer func() {
		timer.Stop()
		if cause := context.Cause(ctx); cause != nil {
			retry, err = cause == timeout, cause
		}
		cancel(nil)
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	resp, err := client.Do(req)
	if err != nil {
		return true, fmt.Errorf("package request: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		// Origin ignored Range: the response is a whole file, never append it.
		if offset > 0 {
			if err := reset(f); err != nil {
				return false, err
			}
			offset = 0
			report(0)
		}
	case http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
		want := fmt.Sprintf("bytes %d-%d/%d", offset, a.Size-1, a.Size)
		if resp.StatusCode != http.StatusPartialContent || resp.Header.Get("Content-Range") != want {
			if err := reset(f); err != nil {
				return false, err
			}
			return true, errors.New("invalid package download range")
		}
	default:
		status := resp.StatusCode
		return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500, fmt.Errorf("package download: %s", resp.Status)
	}
	if resp.ContentLength >= 0 && resp.ContentLength != a.Size-offset {
		return true, fmt.Errorf("%w: unexpected response length %d", ErrIntegrity, resp.ContentLength)
	}

	buf := make([]byte, 64*1024)
	var last time.Time
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if int64(n) > a.Size-offset {
				if err := reset(f); err != nil {
					return false, err
				}
				return false, fmt.Errorf("%w: response exceeds release size", ErrIntegrity)
			}
			timer.Reset(idle)
			if _, err := f.Write(buf[:n]); err != nil {
				return false, err
			}
			offset += int64(n)
			if time.Since(last) >= 250*time.Millisecond || offset == a.Size {
				report(offset)
				last = time.Now()
			}
		}
		if readErr == io.EOF {
			if offset == a.Size {
				return false, nil
			}
			readErr = io.ErrUnexpectedEOF
		}
		if readErr != nil {
			return true, fmt.Errorf("reading package: %w", readErr)
		}
	}
}
