//go:build !darwin

package broker

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

type localStateFile struct {
	Profile struct {
		InfoCache map[string]localStateProfileInfo `json:"info_cache"`
	} `json:"profile"`
}

type localStateProfileInfo struct {
	Name     string `json:"name"`
	GaiaName string `json:"gaia_name"`
	UserName string `json:"user_name"`
	GaiaID   string `json:"gaia_id"`
}

type cachedProfileMatch struct {
	brand      string
	profileDir string
}

// ProfileCorrelator correlates an extension's persistent instance_id UUID against
// Chromium/Helium Local State and Local Extension Settings LevelDB files on non-Darwin platforms.
type ProfileCorrelator struct {
	mu          sync.RWMutex
	browserDirs map[string]string
	diskMatched map[string]cachedProfileMatch
}

// DefaultBrowserDataDirs returns standard Linux user-data roots for Helium, Chrome, Chrome Dev, Edge, and Chromium.
func DefaultBrowserDataDirs() map[string]string {
	cfgDir, err := os.UserConfigDir()
	if err != nil || cfgDir == "" {
		home, herr := os.UserHomeDir()
		if herr != nil || home == "" {
			return map[string]string{}
		}
		cfgDir = filepath.Join(home, ".config")
	}
	return map[string]string{
		"helium":     filepath.Join(cfgDir, "net.imput.helium"),
		"chrome":     filepath.Join(cfgDir, "google-chrome"),
		"chrome-dev": filepath.Join(cfgDir, "google-chrome-unstable"),
		"edge":       filepath.Join(cfgDir, "microsoft-edge"),
		"chromium":   filepath.Join(cfgDir, "chromium"),
	}
}

// NewProfileCorrelator creates a ProfileCorrelator with optional custom user-data directories (for testing).
func NewProfileCorrelator(customDirs map[string]string) *ProfileCorrelator {
	var dirs map[string]string
	if customDirs != nil {
		dirs = make(map[string]string, len(customDirs))
		for k, v := range customDirs {
			dirs[strings.ToLower(strings.TrimSpace(k))] = v
		}
	} else {
		dirs = DefaultBrowserDataDirs()
	}
	return &ProfileCorrelator{
		browserDirs: dirs,
		diskMatched: make(map[string]cachedProfileMatch),
	}
}

// HasDiskCorrelation reports whether instanceID has already been verified against LevelDB on disk.
func (c *ProfileCorrelator) HasDiskCorrelation(instanceID string) bool {
	if c == nil || instanceID == "" {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, ok := c.diskMatched[instanceID]
	return ok
}

func (c *ProfileCorrelator) orderedBrands(preferred string) []string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	pref := strings.ToLower(strings.TrimSpace(preferred))
	seen := make(map[string]bool)
	var out []string
	if pref != "" {
		if _, ok := c.browserDirs[pref]; ok {
			out = append(out, pref)
			seen[pref] = true
		}
	}
	for _, b := range []string{"helium", "chrome", "chrome-dev", "edge", "chromium"} {
		if !seen[b] {
			if _, ok := c.browserDirs[b]; ok {
				out = append(out, b)
				seen[b] = true
			}
		}
	}
	for b := range c.browserDirs {
		if !seen[b] {
			out = append(out, b)
			seen[b] = true
		}
	}
	return out
}

func readLocalStateInfoCache(rootDir string) map[string]localStateProfileInfo {
	data, err := os.ReadFile(filepath.Join(rootDir, "Local State"))
	if err != nil {
		return nil
	}
	var ls localStateFile
	if err := json.Unmarshal(data, &ls); err != nil {
		return nil
	}
	return ls.Profile.InfoCache
}

func candidateProfileDirs(rootDir string, infoCache map[string]localStateProfileInfo) []string {
	seen := make(map[string]bool)
	var dirs []string
	for dir := range infoCache {
		if dir != "" && !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	if !seen["Default"] {
		if st, err := os.Stat(filepath.Join(rootDir, "Default")); err == nil && st.IsDir() {
			seen["Default"] = true
			dirs = append(dirs, "Default")
		}
	}
	matches, _ := filepath.Glob(filepath.Join(rootDir, "Profile *"))
	for _, m := range matches {
		base := filepath.Base(m)
		if !seen[base] {
			seen[base] = true
			dirs = append(dirs, base)
		}
	}
	sort.Strings(dirs)
	return dirs
}

func extensionSettingsContainInstanceID(rootDir, profileDir, instanceID string) bool {
	if instanceID == "" {
		return false
	}
	extDir := filepath.Join(rootDir, profileDir, "Local Extension Settings", CanonicalExtensionID)
	entries, err := os.ReadDir(extDir)
	if err != nil {
		return false
	}
	needle := []byte(instanceID)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".log") && !strings.HasSuffix(name, ".ldb") && !strings.HasSuffix(name, ".sst") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(extDir, name))
		if err != nil {
			continue
		}
		if bytes.Contains(data, needle) {
			return true
		}
	}
	return false
}

func applyInfoCache(meta ProfileMetadata, brand, profileDir string, info localStateProfileInfo) ProfileMetadata {
	if meta.BrowserBrand == "" && brand != "" {
		meta.BrowserBrand = brand
	}
	if profileDir != "" {
		meta.ProfileDir = profileDir
	}
	if info.Name != "" {
		meta.ProfileName = info.Name
	}
	if info.GaiaName != "" {
		meta.GaiaName = info.GaiaName
	}
	if meta.Email == "" && info.UserName != "" {
		meta.Email = info.UserName
	}
	if meta.GaiaID == "" && info.GaiaID != "" {
		meta.GaiaID = info.GaiaID
	}
	return meta
}

// Correlate enriches meta with ProfileDir, ProfileName, GaiaName, Email, and GaiaID
// by matching meta.InstanceID in Local Extension Settings LevelDB files, or falling back
// to (browser_brand, email, gaia_id) in Local State when LevelDB has not flushed yet.
func (c *ProfileCorrelator) Correlate(meta ProfileMetadata) ProfileMetadata {
	if c == nil {
		return meta
	}

	instanceID := strings.TrimSpace(meta.InstanceID)
	isRealUUID := instanceID != "" && !strings.HasPrefix(instanceID, "legacy:")

	if isRealUUID {
		c.mu.RLock()
		cached, ok := c.diskMatched[instanceID]
		rootDir := c.browserDirs[cached.brand]
		c.mu.RUnlock()
		if ok && rootDir != "" {
			infoCache := readLocalStateInfoCache(rootDir)
			if info, exists := infoCache[cached.profileDir]; exists {
				return applyInfoCache(meta, cached.brand, cached.profileDir, info)
			}
			meta.ProfileDir = cached.profileDir
			return meta
		}
	}

	brands := c.orderedBrands(meta.BrowserBrand)

	if isRealUUID {
		for _, brand := range brands {
			c.mu.RLock()
			rootDir := c.browserDirs[brand]
			c.mu.RUnlock()
			if rootDir == "" {
				continue
			}
			infoCache := readLocalStateInfoCache(rootDir)
			dirs := candidateProfileDirs(rootDir, infoCache)
			for _, profileDir := range dirs {
				if extensionSettingsContainInstanceID(rootDir, profileDir, instanceID) {
					c.mu.Lock()
					c.diskMatched[instanceID] = cachedProfileMatch{
						brand:      brand,
						profileDir: profileDir,
					}
					c.mu.Unlock()
					return applyInfoCache(meta, brand, profileDir, infoCache[profileDir])
				}
			}
		}
	}

	emailLower := strings.ToLower(strings.TrimSpace(meta.Email))
	gaiaID := strings.TrimSpace(meta.GaiaID)
	if emailLower != "" || gaiaID != "" {
		for _, brand := range brands {
			c.mu.RLock()
			rootDir := c.browserDirs[brand]
			c.mu.RUnlock()
			if rootDir == "" {
				continue
			}
			infoCache := readLocalStateInfoCache(rootDir)
			if len(infoCache) == 0 {
				continue
			}
			var matchingDirs []string
			for dir, info := range infoCache {
				emailMatch := emailLower != "" && strings.ToLower(strings.TrimSpace(info.UserName)) == emailLower
				gaiaMatch := gaiaID != "" && strings.TrimSpace(info.GaiaID) == gaiaID
				if emailMatch || gaiaMatch {
					matchingDirs = append(matchingDirs, dir)
				}
			}
			if len(matchingDirs) == 1 && meta.ProfileName == "" && meta.ProfileDir == "" {
				dir := matchingDirs[0]
				return applyInfoCache(meta, brand, dir, infoCache[dir])
			}
			if len(matchingDirs) >= 1 {
				for _, dir := range matchingDirs {
					info := infoCache[dir]
					if (meta.ProfileDir != "" && meta.ProfileDir == dir) ||
						(meta.ProfileName != "" && NormalizeForMatch(meta.ProfileName) == NormalizeForMatch(info.Name)) {
						return applyInfoCache(meta, brand, dir, info)
					}
				}
				first := infoCache[matchingDirs[0]]
				if meta.GaiaName == "" && first.GaiaName != "" {
					meta.GaiaName = first.GaiaName
				}
				if meta.Email == "" && first.UserName != "" {
					meta.Email = first.UserName
				}
				if meta.GaiaID == "" && first.GaiaID != "" {
					meta.GaiaID = first.GaiaID
				}
				break
			}
		}
	}

	return meta
}
