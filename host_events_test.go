package kvm

import "testing"

func TestEventMediaLabels(t *testing.T) {
	for path, want := range map[string]string{"": "", "/dev/nbd0": "", "/some/path/a.iso": "a.iso", "https://example.com/disk?test=1": ""} {
		if got := mediaLabel(path); got != want {
			t.Errorf("mediaLabel(%q)=%q, want %q", path, got, want)
		}
	}
}
