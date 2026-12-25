package config

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const maxExternalThemeBytes = 512 * 1024

type externalThemeCacheEntry struct {
	fingerprint string
	presets     []ThemePreset
	warnings    []string
}

var (
	extThemeCacheMu sync.RWMutex
	extThemeCache   = map[string]externalThemeCacheEntry{}
)

// InvalidateExternalThemeCache clears cached external theme discovery results
// (invoked on explicit config reload).
func InvalidateExternalThemeCache() {
	extThemeCacheMu.Lock()
	clear(extThemeCache)
	extThemeCacheMu.Unlock()
	canonicalDirCache.Range(func(k, _ any) bool {
		canonicalDirCache.Delete(k)
		return true
	})
	InvalidateSecretStoreCache()
}

// ThemeDirs returns the ordered directories scanned for external user themes
// (highest precedence first). When configPath is empty or points to the default
// user config, both <configDir>/themes and ~/.config/dodo/themes (or
// $XDG_CONFIG_HOME/dodo/themes) are included so macOS users placing files in
// ~/.config/dodo/themes/ are discovered seamlessly while isolated --config paths
// and unit tests remain completely hermetic.
func ThemeDirs(configPath string) []string {
	var raw []string
	if strings.TrimSpace(configPath) != "" {
		raw = append(raw, filepath.Join(filepath.Dir(configPath), "themes"))
	} else {
		raw = append(raw, filepath.Join(filepath.Dir(Path()), "themes"))
	}

	isDefault := strings.TrimSpace(configPath) == "" || sameCanonicalPath(configPath, Path())
	if isDefault {
		if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
			raw = append(raw, filepath.Join(xdg, "dodo", "themes"))
		} else if home, err := os.UserHomeDir(); err == nil && home != "" {
			raw = append(raw, filepath.Join(home, ".config", "dodo", "themes"))
		}
	}

	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, d := range raw {
		clean := canonicalDir(d)
		if clean == "" || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, d)
	}
	return out
}

type canonicalDirEntry struct {
	path string
	at   time.Time
}

var canonicalDirCache sync.Map // abs dir -> canonicalDirEntry

func canonicalDir(d string) string {
	abs, err := filepath.Abs(d)
	if err != nil {
		return filepath.Clean(d)
	}
	now := time.Now()
	if cached, ok := canonicalDirCache.Load(abs); ok {
		ent := cached.(canonicalDirEntry)
		if now.Sub(ent.at) < 5*time.Second {
			return ent.path
		}
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		canonicalDirCache.Store(abs, canonicalDirEntry{path: real, at: now})
		return real
	}
	return abs
}

func computeThemeDirsFingerprint(dirs []string) (cacheKey string, fingerprint string) {
	var keyB, fpB strings.Builder
	for _, dir := range dirs {
		cdir := canonicalDir(dir)
		keyB.WriteString(cdir)
		keyB.WriteByte('\x00')
		fpB.WriteString(cdir)
		fpB.WriteByte(':')
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			fpB.WriteString(strconv.FormatInt(st.ModTime().UnixNano(), 16))
			fpB.WriteByte('|')
			if entries, err := os.ReadDir(dir); err == nil {
				sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
				for _, ent := range entries {
					if ent.IsDir() || strings.HasPrefix(ent.Name(), ".") {
						continue
					}
					fpB.WriteString(ent.Name())
					fpB.WriteByte('=')
					var info os.FileInfo
					var ierr error
					if ent.Type()&os.ModeSymlink == 0 {
						info, ierr = ent.Info()
					} else {
						info, ierr = os.Stat(filepath.Join(dir, ent.Name()))
					}
					if ierr == nil {
						fpB.WriteString(strconv.FormatInt(info.Size(), 16))
						fpB.WriteByte(':')
						fpB.WriteString(strconv.FormatInt(info.ModTime().UnixNano(), 16))
						fpB.WriteByte(':')
						fpB.WriteString(strconv.FormatUint(uint64(info.Mode()), 16))
					}
					fpB.WriteByte(';')
				}
			}
		} else {
			fpB.WriteString("missing")
		}
		fpB.WriteByte('\n')
	}
	return keyB.String(), fpB.String()
}

func cloneThemePresets(src []ThemePreset) []ThemePreset {
	if len(src) == 0 {
		return nil
	}
	out := make([]ThemePreset, len(src))
	for i, pr := range src {
		pr.Theme = pr.Theme.Clone()
		out[i] = pr
	}
	return out
}

func isIgnoredNonThemeExt(ext string) bool {
	switch ext {
	case ".md", ".markdown", ".txt", ".yaml", ".yml", ".toml",
		".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico",
		".bak", ".orig", ".tmp", ".swp", ".zip", ".tar", ".gz", ".sh":
		return true
	default:
		return false
	}
}

func readRegularThemeFile(path string, maxBytes int64) ([]byte, bool, error) {
	// Pre-stat before open so FIFOs / device nodes never block inside os.Open.
	preInfo, err := os.Stat(path)
	if err != nil {
		return nil, false, err
	}
	if !preInfo.Mode().IsRegular() {
		return nil, false, nil
	}
	if preInfo.Size() > maxBytes {
		return nil, false, fmt.Errorf("file exceeds %d byte limit", maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, nil
	}
	if info.Size() > maxBytes {
		return nil, false, fmt.Errorf("file exceeds %d byte limit", maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(data)) > maxBytes {
		return nil, false, fmt.Errorf("file exceeds %d byte limit", maxBytes)
	}
	return data, true, nil
}

// LoadExternalThemes discovers user themes in ThemeDirs(configPath), caching
// parsed results by directory & entry metadata fingerprint.
// Supported formats:
//   - Native Dodo JSON (*.json)
//   - Base16 / Base24 JSON (*.json with base00..base0F keys)
//   - Ghostty theme files (*.ghostty, *.conf, extensionless/dotted Ghostty files, or Ghostty-schema *.json)
//
// Malformed files emit non-fatal warnings instead of aborting config load.
func LoadExternalThemes(configPath string) ([]ThemePreset, []string) {
	dirs := ThemeDirs(configPath)
	cacheKey, fp := computeThemeDirsFingerprint(dirs)

	extThemeCacheMu.RLock()
	if entry, ok := extThemeCache[cacheKey]; ok && entry.fingerprint == fp {
		presets := cloneThemePresets(entry.presets)
		warns := append([]string(nil), entry.warnings...)
		extThemeCacheMu.RUnlock()
		return presets, warns
	}
	extThemeCacheMu.RUnlock()

	seenNames := map[string]bool{}
	var presets []ThemePreset
	var warnings []string

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			fname := ent.Name()
			if strings.HasPrefix(fname, ".") {
				continue
			}
			ext := strings.ToLower(filepath.Ext(fname))
			isJSON := ext == ".json"
			if !isJSON && isIgnoredNonThemeExt(ext) {
				continue
			}
			fullPath := filepath.Join(dir, fname)
			data, okRegular, err := readRegularThemeFile(fullPath, maxExternalThemeBytes)
			if err != nil {
				if isJSON || ext == ".ghostty" {
					warnings = append(warnings, fmt.Sprintf("theme %s: %v", fname, err))
				}
				continue
			}
			if !okRegular {
				continue
			}

			baseName := fname
			if isJSON || ext == ".ghostty" || ext == ".conf" {
				baseName = strings.TrimSuffix(fname, filepath.Ext(fname))
			}
			defaultName := sanitizeThemeSlug(baseName)
			if defaultName == "" && !isJSON {
				continue
			}
			var preset ThemePreset
			if isJSON {
				preset, err = ParseExternalThemeJSON(defaultName, data)
			} else {
				preset, err = ParseGhosttyTheme(defaultName, data)
			}
			if err != nil {
				// Only warn on explicit theme extensions (.json, .ghostty); ignore stray non-theme files.
				if isJSON || ext == ".ghostty" {
					warnings = append(warnings, fmt.Sprintf("theme %s: %v", fname, err))
				}
				continue
			}
			key := strings.ToLower(preset.Theme.Name)
			if key == "" || key == "auto" || key == "terminal-default" || seenNames[key] {
				continue
			}
			seenNames[key] = true
			preset.Custom = true
			preset.Source = fullPath
			presets = append(presets, preset)
		}
	}

	extThemeCacheMu.Lock()
	extThemeCache[cacheKey] = externalThemeCacheEntry{
		fingerprint: fp,
		presets:     cloneThemePresets(presets),
		warnings:    append([]string(nil), warnings...),
	}
	extThemeCacheMu.Unlock()
	return presets, warnings
}

func mergeThemePresets(builtins, externals []ThemePreset) []ThemePreset {
	if len(externals) == 0 {
		return builtins
	}
	extByName := make(map[string]ThemePreset, len(externals))
	for _, ex := range externals {
		extByName[strings.ToLower(ex.Theme.Name)] = ex
	}

	var mainList, adaptiveList []ThemePreset
	usedExt := map[string]bool{}
	for _, bp := range builtins {
		key := strings.ToLower(bp.Theme.Name)
		if ex, ok := extByName[key]; ok {
			usedExt[key] = true
			mainList = append(mainList, ex)
			continue
		}
		if bp.Tone() == "terminal" {
			adaptiveList = append(adaptiveList, bp)
		} else {
			mainList = append(mainList, bp)
		}
	}
	for _, ex := range externals {
		if !usedExt[strings.ToLower(ex.Theme.Name)] {
			mainList = append(mainList, ex)
		}
	}
	return append(mainList, adaptiveList...)
}

func findThemeInPresets(presets []ThemePreset, name string) (ThemePreset, bool) {
	target := strings.TrimSpace(name)
	if target == "" {
		return ThemePreset{}, false
	}
	for _, preset := range presets {
		if strings.EqualFold(preset.Theme.Name, target) {
			return preset, true
		}
	}
	return ThemePreset{}, false
}

// AllThemePresets returns all built-in presets merged with discovered external
// user themes. External themes sharing a built-in name override that built-in;
// new external themes are inserted before the adaptive terminal presets.
func AllThemePresets(configPath string) []ThemePreset {
	externals, _ := LoadExternalThemes(configPath)
	return mergeThemePresets(ThemePresets(), externals)
}

// FindThemeInConfig resolves a theme name across both built-in presets and
// external themes discovered from configPath's themes directories.
func FindThemeInConfig(configPath, name string) (ThemePreset, bool) {
	return findThemeInPresets(AllThemePresets(configPath), name)
}

func sanitizeThemeSlug(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || r == ' ' || r == '.':
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}

func sanitizeThemeText(s string, maxRunes int) string {
	var b strings.Builder
	prevSpace := false
	count := 0
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
				count++
			}
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
				count++
			}
			continue
		}
		if maxRunes > 0 && count >= maxRunes {
			break
		}
		b.WriteRune(r)
		prevSpace = false
		count++
	}
	return strings.TrimSpace(b.String())
}
