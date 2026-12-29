package usbgadget

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveGadgetEntries(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"functions/hid.usb0", "strings/0x409", "configs/c.1", "configs/c.2"} {
		if err := os.MkdirAll(filepath.Join(root, path), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"c.1", "c.2"} {
		if err := os.Symlink("../../functions/hid.usb0", filepath.Join(root, "configs", name, "hid.usb0")); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := removeGadgetEntries(root); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"functions", "strings", "configs"} {
		entries, err := os.ReadDir(filepath.Join(root, name))
		if err != nil || len(entries) != 0 {
			t.Fatalf("expected intact empty group %s: %v %v", name, entries, err)
		}
	}
}

func TestCleanupDoesNotUnlinkKernelAttributes(t *testing.T) {
	root := t.TempDir()
	config := filepath.Join(root, "configs", "c.1")
	if err := os.MkdirAll(filepath.Join(config, "strings", "0x409"), 0755); err != nil {
		t.Fatal(err)
	}
	attr := filepath.Join(config, "MaxPower")
	if err := os.WriteFile(attr, []byte("250"), 0600); err != nil {
		t.Fatal(err)
	}
	// Ordinary filesystems don't remove kernel-owned groups with the parent:
	// verify the resulting real rmdir error is surfaced, not suppressed.
	if err := removeGadgetEntries(root); err == nil {
		t.Fatal("expected nonempty directory error")
	}
	if _, err := os.Stat(attr); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(config, "strings", "0x409")); !os.IsNotExist(err) {
		t.Fatal("language directory not removed")
	}
}
