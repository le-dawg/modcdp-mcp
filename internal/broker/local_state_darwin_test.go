package broker

import (
	"os"
	"path/filepath"
	"testing"
)

func writeSyntheticExtensionLog(t *testing.T, rootDir, profileDir, extID, filename string, payload []byte) {
	t.Helper()
	dir := filepath.Join(rootDir, profileDir, "Local Extension Settings", extID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, filename), payload, 0o644); err != nil {
		t.Fatalf("write %s: %v", filename, err)
	}
}

func TestLocalStateCorrelation(t *testing.T) {
	tmpDir := t.TempDir()
	chromeRoot := filepath.Join(tmpDir, "Google", "Chrome")
	edgeRoot := filepath.Join(tmpDir, "Microsoft Edge")
	if err := os.MkdirAll(chromeRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(edgeRoot, 0o755); err != nil {
		t.Fatal(err)
	}

	chromeLocalState := `{
  "profile": {
    "info_cache": {
      "Default": {
        "name": "Dabbidō (everything AIR)",
        "gaia_name": "Dabbidō f",
        "user_name": "fukksta69@gmail.com",
        "gaia_id": "103647000178113148421"
      },
      "Profile 2": {
        "name": "Bewerbungen",
        "gaia_name": "Dabbidō f",
        "user_name": "fukksta69@gmail.com",
        "gaia_id": "103647000178113148421"
      },
      "Profile 14": {
        "name": "PHD/Career Profile",
        "gaia_name": "",
        "user_name": "",
        "gaia_id": ""
      },
      "Profile 15": {
        "name": "Dabbidō",
        "gaia_name": "Dabbidō f",
        "user_name": "fukksta69@gmail.com",
        "gaia_id": "103647000178113148421"
      },
      "Profile 19": {
        "name": "IAESTE Hamburg",
        "gaia_name": "IAESTE",
        "user_name": "iaestehamburg@gmail.com",
        "gaia_id": "9988776655"
      }
    }
  }
}`
	if err := os.WriteFile(filepath.Join(chromeRoot, "Local State"), []byte(chromeLocalState), 0o644); err != nil {
		t.Fatal(err)
	}

	// Write synthetic LevelDB .log/.ldb files with embedded binary bytes + instance_id
	writeSyntheticExtensionLog(t, chromeRoot, "Default", CanonicalExtensionID, "000003.log",
		[]byte("\x00\x01modcdp_instance_id\x00\"uuid-default-air-1111\"\x00"))
	writeSyntheticExtensionLog(t, chromeRoot, "Profile 2", CanonicalExtensionID, "000005.ldb",
		[]byte("\xff\xfemodcdp_instance_id\x00\"uuid-profile2-bew-2222\"\x00"))
	writeSyntheticExtensionLog(t, chromeRoot, "Profile 14", CanonicalExtensionID, "000002.log",
		[]byte("\x00\x00modcdp_instance_id:\"uuid-profile14-phd-3333\""))

	correlator := NewProfileCorrelator(map[string]string{
		"chrome": chromeRoot,
		"edge":   edgeRoot,
	})

	// 1. Shared-GAIA Profile "Default" ("Dabbidō (everything AIR)")
	metaAir := correlator.Correlate(ProfileMetadata{
		InstanceID:   "uuid-default-air-1111",
		PortTag:      "main",
		BrowserBrand: "chrome",
		Email:        "fukksta69@gmail.com",
	})
	if metaAir.ProfileDir != "Default" || metaAir.ProfileName != "Dabbidō (everything AIR)" || metaAir.GaiaName != "Dabbidō f" {
		t.Fatalf("unexpected Default correlation: %+v", metaAir)
	}

	// 2. Shared-GAIA Profile "Profile 2" ("Bewerbungen") — disambiguated from Default by LevelDB instance_id!
	metaBew := correlator.Correlate(ProfileMetadata{
		InstanceID:   "uuid-profile2-bew-2222",
		PortTag:      "main",
		BrowserBrand: "chrome",
		Email:        "fukksta69@gmail.com",
	})
	if metaBew.ProfileDir != "Profile 2" || metaBew.ProfileName != "Bewerbungen" {
		t.Fatalf("unexpected Profile 2 correlation: %+v", metaBew)
	}

	// 3. Unsigned Profile "Profile 14" ("PHD/Career Profile") — zero email/gaia_id, correlated by LevelDB instance_id
	metaPhd := correlator.Correlate(ProfileMetadata{
		InstanceID:   "uuid-profile14-phd-3333",
		PortTag:      "main",
		BrowserBrand: "chrome",
	})
	if metaPhd.ProfileDir != "Profile 14" || metaPhd.ProfileName != "PHD/Career Profile" {
		t.Fatalf("unexpected Profile 14 unsigned correlation: %+v", metaPhd)
	}

	// 4. Fallback correlation by (browser_brand, email, gaia_id) when LevelDB hasn't flushed to disk yet
	metaUnflushed := correlator.Correlate(ProfileMetadata{
		InstanceID:   "uuid-profile19-unflushed-4444",
		PortTag:      "main",
		BrowserBrand: "chrome",
		Email:        "iaestehamburg@gmail.com",
	})
	if metaUnflushed.ProfileDir != "Profile 19" || metaUnflushed.ProfileName != "IAESTE Hamburg" || metaUnflushed.GaiaID != "9988776655" {
		t.Fatalf("unexpected fallback correlation before LevelDB flush: %+v", metaUnflushed)
	}

	// Once LevelDB flushes later, re-correlating confirms disk-backed correlation
	writeSyntheticExtensionLog(t, chromeRoot, "Profile 19", CanonicalExtensionID, "000009.log",
		[]byte("modcdp_instance_id=\"uuid-profile19-unflushed-4444\""))
	metaFlushed := correlator.Correlate(metaUnflushed)
	if metaFlushed.ProfileDir != "Profile 19" || metaFlushed.ProfileName != "IAESTE Hamburg" {
		t.Fatalf("unexpected correlation after LevelDB flush: %+v", metaFlushed)
	}
}
