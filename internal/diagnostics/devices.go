package diagnostics

import "path/filepath"

// LogDeviceFiles checks core device files exist.
func (d *Diagnostics) LogDeviceFiles() {
	d.logger.Info().Msg("--- Device Files ---")

	deviceFiles := []string{
		"/dev/video-camera0",
		"/dev/v4l-subdev3",
	}

	for _, path := range deviceFiles {
		d.checkFileLog(filepath.Base(path), path)
	}
}
