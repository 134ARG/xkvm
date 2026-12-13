// Package vencclock raises only the encoder's devfreq minimum. The app owns
// this lease, not the native encoder process that may restart during a call.
package vencclock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

type Status struct {
	Available bool  `json:"available"`
	CurrentHz int64 `json:"currentHz,omitempty"`
	MinimumHz int64 `json:"minimumHz,omitempty"`
	MaximumHz int64 `json:"maximumHz,omitempty"`
	Failed    bool  `json:"failed,omitempty"`
}

type Controller struct {
	mu                sync.Mutex
	dir, journal      string
	original, applied int64
	closed, failed    bool
}

func New(dir, journal string) *Controller {
	return &Controller{dir: dir, journal: journal}
}

func (c *Controller) read(name string) (int64, error) {
	data, err := os.ReadFile(filepath.Join(c.dir, name))
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("invalid %s: %q", name, data)
	}
	return v, nil
}

// Choose only an advertised operating point within the administrator's cap.
func (c *Controller) limits() (int64, int64, error) {
	low, err := c.read("min_freq")
	if err != nil {
		return 0, 0, err
	}
	high, err := c.read("max_freq")
	if err != nil {
		return 0, 0, err
	}
	raw, err := os.ReadFile(filepath.Join(c.dir, "available_frequencies"))
	if err != nil {
		return 0, 0, err
	}
	var target int64
	for _, s := range strings.Fields(string(raw)) {
		v, err := strconv.ParseInt(s, 10, 64)
		if err == nil && v > target && v <= high {
			target = v
		}
	}
	if target == 0 {
		return 0, 0, errors.New("no usable VENC frequency")
	}
	return low, target, nil
}

func (c *Controller) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	low, high, err := c.limits()
	current, _ := c.read("cur_freq")
	return Status{Available: err == nil, MinimumHz: low, MaximumHz: high, CurrentHz: current, Failed: c.failed}
}

func (c *Controller) write(hz int64) error {
	// Do not create a regular file if a driver was removed.
	f, err := os.OpenFile(filepath.Join(c.dir, "min_freq"), os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, hz)
	return errors.Join(err, f.Close())
}

// Recover a previous app process's lease after an abrupt exit. The journal
// is in /run so it cannot carry stale settings over a reboot.
func (c *Controller) Recover() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	data, err := os.ReadFile(c.journal)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var low, high int64
	if _, err = fmt.Sscan(string(data), &low, &high); err != nil || low < 0 || high <= low {
		return errors.New("invalid VENC clock journal")
	}
	c.original, c.applied = low, high
	return c.release()
}

func (c *Controller) release() error {
	if c.applied == 0 {
		return nil
	}
	current, err := c.read("min_freq")
	if err != nil {
		return err
	}
	// A different value indicates someone else changed the policy mid-stream.
	if current == c.applied {
		if err = c.write(c.original); err != nil {
			return err
		}
	}
	if err = os.Remove(c.journal); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	c.applied = 0
	return nil
}

func (c *Controller) Set(enabled bool) (err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer func() { c.failed = err != nil }()
	if !enabled || c.closed {
		return c.release()
	}
	if c.applied != 0 {
		return nil
	}
	low, high, err := c.limits()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if low >= high {
		return nil
	}
	// Save the old minimum before the first write. A repeated start (native
	// restart, codec change, overlapping ICE sessions) cannot replace it.
	f, err := os.OpenFile(c.journal, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, low, high)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(c.journal)
		return err
	}
	c.original, c.applied = low, high
	if err = c.write(high); err != nil {
		return errors.Join(err, c.release())
	}
	actual, err := c.read("min_freq")
	if err != nil || actual != high {
		return errors.Join(fmt.Errorf("VENC minimum %d Hz not applied (read %d)", high, actual), err, c.release())
	}
	return nil
}

func (c *Controller) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	return c.release()
}
