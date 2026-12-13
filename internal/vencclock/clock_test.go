package vencclock

import (
	"os"
	"path/filepath"
	"testing"
)

func put(t *testing.T, c *Controller, name, value string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, name), []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}
func board(t *testing.T) *Controller {
	dir := t.TempDir()
	c := New(dir, filepath.Join(dir, "lease"))
	put(t, c, "available_frequencies", "400000000 297000000 500000000\n")
	put(t, c, "min_freq", "297000000")
	put(t, c, "max_freq", "400000000")
	put(t, c, "cur_freq", "297000000")
	put(t, c, "governor", "venc_ondemand")
	return c
}
func expectFloor(t *testing.T, c *Controller, hz int64) {
	t.Helper()
	if got := c.Status(); !got.Available || got.MinimumHz != hz || got.CurrentHz != 297000000 || got.MaximumHz != 400000000 {
		t.Fatal(got)
	}
	if v, _ := os.ReadFile(filepath.Join(c.dir, "governor")); string(v) != "venc_ondemand" {
		t.Fatal("governor changed")
	}
}
func TestStreamLifecycle(t *testing.T) {
	c := board(t)
	for _, v := range []bool{true, true, false, true} {
		if err := c.Set(v); err != nil {
			t.Fatal(err)
		}
		if v {
			expectFloor(t, c, 400000000)
		} else {
			expectFloor(t, c, 297000000)
		}
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Set(true); err != nil {
		t.Fatal(err)
	}
	expectFloor(t, c, 297000000)
	if _, err := os.Stat(c.journal); !os.IsNotExist(err) {
		t.Fatal("lease not removed")
	}
}
func TestExternalChangesAndCrashRecovery(t *testing.T) {
	c := board(t)
	if err := c.Set(true); err != nil {
		t.Fatal(err)
	}
	next := New(c.dir, c.journal)
	if err := next.Recover(); err != nil {
		t.Fatal(err)
	}
	expectFloor(t, next, 297000000)
	if err := next.Set(true); err != nil {
		t.Fatal(err)
	}
	put(t, c, "min_freq", "350000000")
	if err := next.Set(false); err != nil {
		t.Fatal(err)
	}
	expectFloor(t, next, 350000000)
	put(t, c, "min_freq", "400000000")
	if err := next.Set(true); err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
	expectFloor(t, next, 400000000)
}
func TestUnsupportedOrUnwritable(t *testing.T) {
	c := New(t.TempDir(), "")
	if err := c.Set(true); err != nil || c.Status().Available {
		t.Fatal(err)
	}
	c = board(t)
	c.journal = c.dir
	if err := c.Set(true); err == nil || !c.Status().Failed {
		t.Fatal("boosted without ability to restore")
	}
	expectFloor(t, c, 297000000)
}
