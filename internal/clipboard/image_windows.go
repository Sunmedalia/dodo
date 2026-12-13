//go:build windows

package clipboard

import (
	"bytes"
	"context"
	"os"
	"os/exec"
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

// ReadImage reads a bitmap image from the Windows clipboard via PowerShell.
func ReadImage() ([]byte, string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tmpFile, err := os.CreateTemp("", "dodo-clip-*.png")
	if err != nil {
		return nil, "", false
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPath)

	ps := `Add-Type -AssemblyName System.Windows.Forms; $img = [System.Windows.Forms.Clipboard]::GetImage(); if ($img -ne $null) { $img.Save('` + tmpPath + `', [System.Drawing.Imaging.ImageFormat]::Png) } else { exit 1 }`
	if err := exec.CommandContext(ctx, "powershell", "-NoProfile", "-Command", ps).Run(); err != nil {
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
}
