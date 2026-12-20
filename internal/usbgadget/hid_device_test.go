package usbgadget

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHIDNodeFollowsFunction(t *testing.T) {
	u := &UsbGadget{kvmGadgetPath: t.TempDir(), configMap: defaultGadgetConfig}
	for _, key := range []string{"relative_mouse", "keyboard", "absolute_mouse"} {
		dir, err := u.GetPath(key)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if _, err = u.hidDevicePath(key); err == nil {
			t.Fatal("must not guess missing node")
		}
		for _, tc := range []struct{ dev, want string }{{"241:3\n", "/dev/hidg3"}, {"241:1", "/dev/hidg1"}, {"241:-1", ""}, {"241:1x", ""}, {"garbage", ""}} {
			if err = os.WriteFile(filepath.Join(dir, "dev"), []byte(tc.dev), 0644); err != nil {
				t.Fatal(err)
			}
			got, err := u.hidDevicePath(key)
			if got != tc.want || (err != nil) != (tc.want == "") {
				t.Fatalf("%s %s: got %q, %v", key, tc.dev, got, err)
			}
		}
	}
}
