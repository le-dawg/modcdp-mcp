package broker

import (
	"strings"
	"testing"
)

func makeTestSlot(meta ProfileMetadata, state BrowserState) *BrowserSlot {
	return &BrowserSlot{
		state: state,
		meta:  meta,
	}
}

func TestProfileResolverNormalizeForMatch(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"Dabbidō (everything AIR)", "dabbido everything air"},
		{"Dabbido\u0304 (everything AIR)", "dabbido everything air"},
		{"Dabbidō f", "dabbido f"},
		{"PHD/Career Profile", "phd career profile"},
		{"fukksta69@gmail.com", "fukksta69 gmail com"},
		{"chrome:dabbido-everything-air", "chrome dabbido everything air"},
		{"Bewerbungen_2026-ÄÖÜß", "bewerbungen 2026 aouss"},
	}

	for _, tc := range cases {
		got := NormalizeForMatch(tc.in)
		if got != tc.want {
			t.Errorf("NormalizeForMatch(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestProfileResolverComputeSlotID(t *testing.T) {
	existing := map[string]bool{}
	m1 := ProfileMetadata{
		BrowserBrand: "chrome",
		ProfileName:  "Dabbidō (everything AIR)",
		InstanceID:   "11111111-2222-3333-4444-555555555555",
	}
	id1 := ComputeSlotID(m1, existing)
	if id1 != "chrome:dabbido-everything-air" {
		t.Fatalf("expected chrome:dabbido-everything-air, got %q", id1)
	}
	existing[id1] = true

	// Duplicate name disambiguates with -2
	id2 := ComputeSlotID(m1, existing)
	if id2 != "chrome:dabbido-everything-air-2" {
		t.Fatalf("expected chrome:dabbido-everything-air-2, got %q", id2)
	}
	existing[id2] = true

	// Alias takes precedence over ProfileName
	mAlias := ProfileMetadata{
		BrowserBrand: "edge",
		ProfileName:  "Profile 1",
		ProfileAlias: "Work Edge",
		InstanceID:   "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
	}
	idAlias := ComputeSlotID(mAlias, existing)
	if idAlias != "edge:work-edge" {
		t.Fatalf("expected edge:work-edge, got %q", idAlias)
	}
}

func TestProfileResolverMatchSlotsTiersAndAmbiguity(t *testing.T) {
	slotAir := makeTestSlot(ProfileMetadata{
		SlotID:       "chrome:dabbido-everything-air",
		InstanceID:   "uuid-air-1111",
		PortTag:      "main",
		BrowserBrand: "chrome",
		ProfileDir:   "Default",
		ProfileName:  "Dabbidō (everything AIR)",
		GaiaName:     "Dabbidō f",
		Email:        "fukksta69@gmail.com",
		GaiaID:       "103647000178113148421",
	}, StateReady)

	slotBewerbungen := makeTestSlot(ProfileMetadata{
		SlotID:       "chrome:bewerbungen",
		InstanceID:   "uuid-bew-2222",
		PortTag:      "main",
		BrowserBrand: "chrome",
		ProfileDir:   "Profile 2",
		ProfileName:  "Bewerbungen",
		GaiaName:     "Dabbidō f",
		Email:        "fukksta69@gmail.com",
		GaiaID:       "103647000178113148421",
	}, StateReady)

	slotPhd := makeTestSlot(ProfileMetadata{
		SlotID:       "chrome:phd-career-profile",
		InstanceID:   "uuid-phd-3333",
		PortTag:      "main",
		BrowserBrand: "chrome",
		ProfileDir:   "Profile 14",
		ProfileName:  "PHD/Career Profile",
	}, StateReady)

	slotEdge := makeTestSlot(ProfileMetadata{
		SlotID:       "edge:iaeste",
		InstanceID:   "uuid-edge-4444",
		PortTag:      "dev",
		BrowserBrand: "edge",
		ProfileDir:   "Default",
		ProfileName:  "IAESTE Work",
		Email:        "iaestehamburg@gmail.com",
		ProfileAlias: "iaeste-edge",
	}, StateReady)

	slotConnecting := makeTestSlot(ProfileMetadata{
		SlotID:       "chrome:connecting",
		InstanceID:   "uuid-conn-5555",
		BrowserBrand: "chrome",
		ProfileName:  "Connecting Profile",
	}, StateConnecting)

	allSlots := []*BrowserSlot{slotAir, slotBewerbungen, slotPhd, slotEdge, slotConnecting}

	// 1. Tier 1 exact match on SlotID, InstanceID, ProfileAlias, ProfileName, ProfileDir, BrowserBrand
	got, err := MatchSlots("chrome:dabbido-everything-air", allSlots, false)
	if err != nil || len(got) != 1 || got[0] != slotAir {
		t.Fatalf("Tier 1 SlotID match failed: got=%v err=%v", got, err)
	}

	got, err = MatchSlots("uuid-phd-3333", allSlots, false)
	if err != nil || len(got) != 1 || got[0] != slotPhd {
		t.Fatalf("Tier 1 InstanceID match failed: got=%v err=%v", got, err)
	}

	got, err = MatchSlots("iaeste-edge", allSlots, false)
	if err != nil || len(got) != 1 || got[0] != slotEdge {
		t.Fatalf("Tier 1 ProfileAlias match failed: got=%v err=%v", got, err)
	}

	got, err = MatchSlots("edge", allSlots, false)
	if err != nil || len(got) != 1 || got[0] != slotEdge {
		t.Fatalf("Tier 1 BrowserBrand match failed: got=%v err=%v", got, err)
	}

	got, err = MatchSlots("Profile 14", allSlots, false)
	if err != nil || len(got) != 1 || got[0] != slotPhd {
		t.Fatalf("Tier 1 ProfileDir match failed: got=%v err=%v", got, err)
	}

	// 2. Tier 2 all-token diacritic-insensitive substring match ("Dabbido AIR" -> "Dabbidō (everything AIR)")
	got, err = MatchSlots("Dabbido AIR", allSlots, false)
	if err != nil || len(got) != 1 || got[0] != slotAir {
		t.Fatalf("Tier 2 diacritic substring match 'Dabbido AIR' failed: got=%v err=%v", got, err)
	}

	got, err = MatchSlots("career phd", allSlots, false)
	if err != nil || len(got) != 1 || got[0] != slotPhd {
		t.Fatalf("Tier 2 multi-token match 'career phd' failed: got=%v err=%v", got, err)
	}

	// 3. Tier 3 bounded Damerau-Levenshtein typo fallback ("Dabido AIR" -> "Dabbidō (everything AIR)")
	got, err = MatchSlots("Dabido AIR", allSlots, false)
	if err != nil || len(got) != 1 || got[0] != slotAir {
		t.Fatalf("Tier 3 typo fallback 'Dabido AIR' failed: got=%v err=%v", got, err)
	}

	got, err = MatchSlots("Bewerbngen", allSlots, false)
	if err != nil || len(got) != 1 || got[0] != slotBewerbungen {
		t.Fatalf("Tier 3 typo fallback 'Bewerbngen' failed: got=%v err=%v", got, err)
	}

	// 4. Ambiguity handling on shared email ("fukksta69@gmail.com")
	// For action tools (isDiscovery=false), must fail with AMBIGUOUS_PROFILE and list candidates
	_, err = MatchSlots("fukksta69@gmail.com", allSlots, false)
	if err == nil || !strings.Contains(err.Error(), string(ErrAmbiguousProfile)) {
		t.Fatalf("expected AMBIGUOUS_PROFILE on shared email for action tool, got: %v", err)
	}
	if !strings.Contains(err.Error(), "chrome:dabbido-everything-air") || !strings.Contains(err.Error(), "chrome:bewerbungen") {
		t.Fatalf("expected candidate slot IDs in AMBIGUOUS_PROFILE error, got: %v", err)
	}

	// For discovery tools (isDiscovery=true), shared email returns both matching slots
	got, err = MatchSlots("fukksta69@gmail.com", allSlots, true)
	if err != nil || len(got) != 2 {
		t.Fatalf("expected 2 slots on shared email for discovery tool, got=%d err=%v", len(got), err)
	}

	// 5. Wildcard "any" / "" behavior
	_, err = MatchSlots("any", allSlots, false)
	if err == nil || !strings.Contains(err.Error(), string(ErrAmbiguousProfile)) {
		t.Fatalf("expected AMBIGUOUS_PROFILE on 'any' with multiple ready slots for action tool, got: %v", err)
	}

	got, err = MatchSlots("any", allSlots, true)
	if err != nil || len(got) != 4 {
		t.Fatalf("expected all 4 ready slots on 'any' for discovery tool, got=%d err=%v", len(got), err)
	}

	// Single ready slot with "any" and isDiscovery=false succeeds
	got, err = MatchSlots("any", []*BrowserSlot{slotAir, slotConnecting}, false)
	if err != nil || len(got) != 1 || got[0] != slotAir {
		t.Fatalf("expected single ready slot on 'any' when only 1 ready, got=%v err=%v", got, err)
	}

	// 6. PROFILE_NOT_FOUND when no tier matches
	_, err = MatchSlots("nonexistent-profile-xyz", allSlots, false)
	if err == nil || !strings.Contains(err.Error(), string(ErrProfileNotFound)) {
		t.Fatalf("expected PROFILE_NOT_FOUND, got: %v", err)
	}

	// 7. BROWSER_UNAVAILABLE when zero ready slots exist
	_, err = MatchSlots("any", []*BrowserSlot{slotConnecting}, true)
	if err == nil || !strings.Contains(err.Error(), string(ErrBrowserUnavailable)) {
		t.Fatalf("expected BROWSER_UNAVAILABLE when 0 ready slots, got: %v", err)
	}
}
