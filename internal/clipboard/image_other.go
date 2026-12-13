//go:build !windows

package clipboard

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

const maxClipboardImageBytes = 10 * 1024 * 1024 // 10 MiB

// DetectImageMIME sniffs common image formats from leading magic bytes.
func DetectImageMIME(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a"))):
		return "image/gif"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	default:
		return ""
	}
}

// ReadImage reads an image payload from the system clipboard if one is present.
func ReadImage() ([]byte, string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	switch runtime.GOOS {
	case "darwin":
		if path, err := exec.LookPath("pngpaste"); err == nil {
			out, err := exec.CommandContext(ctx, path, "-").Output()
			if err == nil && len(out) > 0 && len(out) <= maxClipboardImageBytes {
				if mime := DetectImageMIME(out); mime != "" {
					return out, mime, true
				}
			}
		}
		tmpFile, err := os.CreateTemp("", "dodo-clip-*.png")
		if err != nil {
			return nil, "", false
		}
		tmpPath := tmpFile.Name()
		_ = tmpFile.Close()
		defer os.Remove(tmpPath)

		script := `set outFile to POSIX file "` + filepath.ToSlash(tmpPath) + `"
try
	set imgData to the clipboard as «class PNGf»
	set fh to open for access outFile with write permission
	set eof fh to 0
	write imgData to fh
	close access fh
on error
	try
		close access outFile
	end try
	error "no image"
end try`
		if err := exec.CommandContext(ctx, "osascript", "-e", script).Run(); err != nil {
			return nil, "", false
		}
		data, err := os.ReadFile(tmpPath)
		if err != nil || len(data) == 0 || len(data) > maxClipboardImageBytes {
			return nil, "", false
		}
		if mime := DetectImageMIME(data); mime != "" {
			return data, mime, true
		}
		return nil, "", false

	default:
		if os.Getenv("WAYLAND_DISPLAY") != "" {
			if p, err := exec.LookPath("wl-paste"); err == nil {
				for _, mime := range []string{"image/png", "image/jpeg", "image/webp"} {
					out, err := exec.CommandContext(ctx, p, "--no-newline", "--type", mime).Output()
					if err == nil && len(out) > 0 && len(out) <= maxClipboardImageBytes {
						if detected := DetectImageMIME(out); detected != "" {
							return out, detected, true
						}
					}
				}
			}
		}
		if os.Getenv("DISPLAY") != "" {
			if p, err := exec.LookPath("xclip"); err == nil {
				for _, mime := range []string{"image/png", "image/jpeg"} {
					out, err := exec.CommandContext(ctx, p, "-selection", "clipboard", "-t", mime, "-o").Output()
					if err == nil && len(out) > 0 && len(out) <= maxClipboardImageBytes {
						if detected := DetectImageMIME(out); detected != "" {
							return out, detected, true
						}
					}
				}
			}
		}
		return nil, "", false
	}
}
