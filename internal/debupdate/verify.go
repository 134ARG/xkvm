package debupdate

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// PackageVersion converts the release version to the spelling used by dpkg.
func PackageVersion(version string) string {
	return strings.NewReplacer("+dev", "~dev", "-dev", "~dev").Replace(version)
}

// VerifyPackage checks the control fields and walks the data archive without
// extracting files or running any maintainer scripts.
func VerifyPackage(ctx context.Context, path, version string) error {
	version = PackageVersion(version)
	out, err := exec.CommandContext(ctx, "dpkg-deb", "--field", path, "Package", "Version", "Architecture").Output()
	if err != nil {
		return fmt.Errorf("reading package metadata: %w", err)
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok {
			fields[k] = strings.TrimSpace(v)
		}
	}
	if fields["Package"] != "xkvm" || fields["Architecture"] != "arm64" || fields["Version"] != version {
		return fmt.Errorf("%w: expected xkvm %s arm64", ErrIntegrity, version)
	}
	if err := exec.CommandContext(ctx, "dpkg-deb", "--contents", path).Run(); err != nil {
		return fmt.Errorf("%w: cannot read package contents: %w", ErrIntegrity, err)
	}
	return nil
}
