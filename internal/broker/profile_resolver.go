package broker

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// ProfileMetadata holds rich identity and correlation attributes for a connected browser profile slot.
type ProfileMetadata struct {
	SlotID         string `json:"slot_id"`
	InstanceID     string `json:"instance_id"`
	PortTag        string `json:"port_tag"`
	BrowserBrand   string `json:"browser_brand"`
	BrowserVersion string `json:"browser_version,omitempty"`
	ProfileDir     string `json:"profile_dir,omitempty"`
	ProfileName    string `json:"profile_name,omitempty"`
	GaiaName       string `json:"gaia_name,omitempty"`
	Email          string `json:"email,omitempty"`
	GaiaID         string `json:"gaia_id,omitempty"`
	ProfileAlias   string `json:"profile_alias,omitempty"`
	ExtVersion     string `json:"ext_version,omitempty"`
	BuildHash      string `json:"build_hash,omitempty"`
}

// CandidateSummary is included in AMBIGUOUS_PROFILE and PROFILE_NOT_FOUND error payloads.
type CandidateSummary struct {
	SlotID       string `json:"slot_id"`
	ProfileName  string `json:"profile_name,omitempty"`
	ProfileAlias string `json:"profile_alias,omitempty"`
	Email        string `json:"email,omitempty"`
	BrowserBrand string `json:"browser_brand,omitempty"`
	ProfileDir   string `json:"profile_dir,omitempty"`
	PortTag      string `json:"port_tag,omitempty"`
}

var diacriticFoldMap = map[rune]string{
	'ā': "a", 'á': "a", 'à': "a", 'â': "a", 'ä': "a", 'ã': "a", 'å': "a", 'ą': "a", 'ă': "a",
	'ć': "c", 'č': "c", 'ç': "c", 'ĉ': "c",
	'ď': "d", 'đ': "d",
	'ē': "e", 'é': "e", 'è': "e", 'ê': "e", 'ë': "e", 'ę': "e", 'ě': "e", 'ė': "e",
	'ğ': "g", 'ĝ': "g", 'ģ': "g",
	'ī': "i", 'í': "i", 'ì': "i", 'î': "i", 'ï': "i", 'į': "i", 'ı': "i",
	'ķ': "k",
	'ł': "l", 'ľ': "l", 'ĺ': "l", 'ļ': "l",
	'ń': "n", 'ñ': "n", 'ň': "n", 'ņ': "n",
	'ō': "o", 'ó': "o", 'ò': "o", 'ô': "o", 'ö': "o", 'õ': "o", 'ø': "o", 'ő': "o",
	'ŕ': "r", 'ř': "r",
	'ś': "s", 'š': "s", 'ş': "s", 'ș': "s", 'ß': "ss",
	'ť': "t", 'ţ': "t", 'ț': "t",
	'ū': "u", 'ú': "u", 'ù': "u", 'û': "u", 'ü': "u", 'ů': "u", 'ű': "u", 'ų': "u",
	'ý': "y", 'ÿ': "y",
	'ź': "z", 'ż': "z", 'ž': "z",
	'æ': "ae", 'œ': "oe",
}

// NormalizeForMatch folds Unicode diacritics (both precomposed runes like 'ō' and NFD combining marks),
// converts to lowercase, replaces punctuation/separators with spaces, and collapses whitespace.
func NormalizeForMatch(s string) string {
	var b strings.Builder
	b.Grow(len(s))

	lastSpace := true
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) {
			// Skip NFD non-spacing combining marks (0x0300-0x036F etc.)
			continue
		}
		lower := unicode.ToLower(r)
		if folded, ok := diacriticFoldMap[lower]; ok {
			b.WriteString(folded)
			lastSpace = false
			continue
		}
		if unicode.IsLetter(lower) || unicode.IsDigit(lower) {
			b.WriteRune(lower)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}

	return strings.TrimSpace(b.String())
}

// ComputeSlotID generates a deterministic, human-readable slot identifier such as
// "chrome:dabbido-everything-air" and disambiguates collisions using existing.
func ComputeSlotID(meta ProfileMetadata, existing map[string]bool) string {
	brand := strings.TrimSpace(strings.ToLower(meta.BrowserBrand))
	if brand == "" {
		brand = "chrome"
	}

	label := strings.TrimSpace(meta.ProfileAlias)
	if label == "" {
		label = strings.TrimSpace(meta.ProfileName)
	}
	if label == "" {
		label = strings.TrimSpace(meta.GaiaName)
	}
	if label == "" && meta.Email != "" {
		parts := strings.SplitN(meta.Email, "@", 2)
		label = parts[0]
	}
	if label == "" {
		label = strings.TrimSpace(meta.ProfileDir)
	}
	if label == "" && len(meta.InstanceID) >= 8 {
		label = meta.InstanceID[:8]
	}
	if label == "" {
		label = meta.PortTag
	}
	if label == "" {
		label = "default"
	}

	norm := NormalizeForMatch(label)
	slug := strings.ReplaceAll(norm, " ", "-")
	if slug == "" {
		slug = "default"
	}

	base := fmt.Sprintf("%s:%s", brand, slug)
	if existing == nil || !existing[base] {
		return base
	}

	for i := 2; ; i++ {
		candidate := fmt.Sprintf("%s-%d", base, i)
		if !existing[candidate] {
			return candidate
		}
	}
}

// DamerauLevenshtein computes the Optimal String Alignment / Damerau-Levenshtein edit distance between two strings.
func DamerauLevenshtein(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	la := len(ra)
	lb := len(rb)

	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}

	dp := make([][]int, la+1)
	for i := range dp {
		dp[i] = make([]int, lb+1)
		dp[i][0] = i
	}
	for j := 0; j <= lb; j++ {
		dp[0][j] = j
	}

	for i := 1; i <= la; i++ {
		for j := 1; j <= lb; j++ {
			cost := 0
			if ra[i-1] != rb[j-1] {
				cost = 1
			}
			del := dp[i-1][j] + 1
			ins := dp[i][j-1] + 1
			sub := dp[i-1][j-1] + cost
			best := del
			if ins < best {
				best = ins
			}
			if sub < best {
				best = sub
			}
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				trans := dp[i-2][j-2] + 1
				if trans < best {
					best = trans
				}
			}
			dp[i][j] = best
		}
	}

	return dp[la][lb]
}

func maxEditsForLength(runeLen int) int {
	switch {
	case runeLen < 4:
		return 0
	case runeLen <= 6:
		return 1
	default:
		return 2
	}
}

func summarizeCandidates(slots []*BrowserSlot) []CandidateSummary {
	out := make([]CandidateSummary, 0, len(slots))
	for _, s := range slots {
		m := s.Meta()
		out = append(out, CandidateSummary{
			SlotID:       m.SlotID,
			ProfileName:  m.ProfileName,
			ProfileAlias: m.ProfileAlias,
			Email:        m.Email,
			BrowserBrand: m.BrowserBrand,
			ProfileDir:   m.ProfileDir,
			PortTag:      m.PortTag,
		})
	}
	return out
}

// AmbiguousProfileError formats a structured AMBIGUOUS_PROFILE error listing matching candidates.
func AmbiguousProfileError(query string, matches []*BrowserSlot) error {
	b, _ := json.Marshal(summarizeCandidates(matches))
	return fmt.Errorf("%s: query %q matched %d profiles; specify a more specific profile (e.g. slot_id or profile_name). Candidates: %s",
		ErrAmbiguousProfile, query, len(matches), string(b))
}

// ProfileNotFoundError formats a structured PROFILE_NOT_FOUND error listing connected profiles.
func ProfileNotFoundError(query string, readySlots []*BrowserSlot) error {
	b, _ := json.Marshal(summarizeCandidates(readySlots))
	return fmt.Errorf("%s: no connected profile matched %q. Connected profiles: %s",
		ErrProfileNotFound, query, string(b))
}

// MatchSlots resolves a profile query against all connected slots using the 3-tier matching algorithm:
// Tier 1: Exact normalized attribute match
// Tier 2: All-token diacritic-insensitive substring match
// Tier 3: Bounded Damerau-Levenshtein typo fallback
func MatchSlots(query string, slots []*BrowserSlot, isDiscovery bool) ([]*BrowserSlot, error) {
	ready := make([]*BrowserSlot, 0, len(slots))
	for _, s := range slots {
		if s != nil && s.State() == StateReady {
			ready = append(ready, s)
		}
	}

	sort.Slice(ready, func(i, j int) bool {
		mi := ready[i].Meta()
		mj := ready[j].Meta()
		if mi.SlotID != mj.SlotID {
			return mi.SlotID < mj.SlotID
		}
		return mi.InstanceID < mj.InstanceID
	})

	if len(ready) == 0 {
		return nil, ErrBrowserUnavailable
	}

	rawQ := strings.TrimSpace(strings.ToLower(query))
	if rawQ == "" || rawQ == "any" || rawQ == "all" || rawQ == "*" {
		if isDiscovery {
			return ready, nil
		}
		if len(ready) == 1 {
			return ready, nil
		}
		return nil, AmbiguousProfileError(query, ready)
	}

	normQ := NormalizeForMatch(query)
	if normQ == "" {
		return nil, ProfileNotFoundError(query, ready)
	}

	// Tier 1: Exact match on any individual identity field
	var tier1 []*BrowserSlot
	for _, s := range ready {
		m := s.Meta()
		emailLocal := ""
		if idx := strings.IndexByte(m.Email, '@'); idx > 0 {
			emailLocal = m.Email[:idx]
		}
		rawCandidates := []string{
			strings.ToLower(m.SlotID),
			strings.ToLower(m.InstanceID),
			strings.ToLower(m.Email),
			strings.ToLower(m.BrowserBrand),
			strings.ToLower(m.PortTag),
		}
		matched := false
		for _, rc := range rawCandidates {
			if rc != "" && rc == rawQ {
				matched = true
				break
			}
		}
		if !matched {
			normCandidates := []string{
				NormalizeForMatch(m.SlotID),
				NormalizeForMatch(m.InstanceID),
				NormalizeForMatch(m.ProfileAlias),
				NormalizeForMatch(m.Email),
				NormalizeForMatch(emailLocal),
				NormalizeForMatch(m.ProfileName),
				NormalizeForMatch(m.GaiaName),
				NormalizeForMatch(m.ProfileDir),
				NormalizeForMatch(m.BrowserBrand),
				NormalizeForMatch(m.PortTag),
			}
			for _, nc := range normCandidates {
				if nc != "" && nc == normQ {
					matched = true
					break
				}
			}
		}
		if matched {
			tier1 = append(tier1, s)
		}
	}

	if len(tier1) > 0 {
		if len(tier1) > 1 && !isDiscovery {
			return nil, AmbiguousProfileError(query, tier1)
		}
		return tier1, nil
	}

	// Tier 2: All-token diacritic-insensitive substring match
	tokens := strings.Fields(normQ)
	type slotHaystack struct {
		slot     *BrowserSlot
		haystack string
		words    []string
	}
	haystacks := make([]slotHaystack, 0, len(ready))
	var tier2 []*BrowserSlot

	for _, s := range ready {
		m := s.Meta()
		composite := strings.Join([]string{
			m.SlotID,
			m.InstanceID,
			m.ProfileAlias,
			m.ProfileName,
			m.GaiaName,
			m.Email,
			m.ProfileDir,
			m.BrowserBrand,
			m.PortTag,
		}, " ")
		normH := NormalizeForMatch(composite)
		haystacks = append(haystacks, slotHaystack{
			slot:     s,
			haystack: normH,
			words:    strings.Fields(normH),
		})

		allPresent := true
		for _, tok := range tokens {
			if !strings.Contains(normH, tok) {
				allPresent = false
				break
			}
		}
		if allPresent {
			tier2 = append(tier2, s)
		}
	}

	if len(tier2) > 0 {
		if len(tier2) > 1 && !isDiscovery {
			return nil, AmbiguousProfileError(query, tier2)
		}
		return tier2, nil
	}

	// Tier 3: Bounded Damerau-Levenshtein typo fallback
	var tier3 []*BrowserSlot
	for _, sh := range haystacks {
		allFuzzyMatch := true
		for _, tok := range tokens {
			tokRunes := []rune(tok)
			maxEdits := maxEditsForLength(len(tokRunes))
			tokMatched := false
			for _, w := range sh.words {
				if maxEdits == 0 {
					if w == tok {
						tokMatched = true
						break
					}
					continue
				}
				if DamerauLevenshtein(tok, w) <= maxEdits {
					tokMatched = true
					break
				}
				wRunes := []rune(w)
				if len(wRunes) > len(tokRunes) {
					prefix := string(wRunes[:len(tokRunes)])
					if DamerauLevenshtein(tok, prefix) <= maxEdits {
						tokMatched = true
						break
					}
				}
			}
			if !tokMatched {
				allFuzzyMatch = false
				break
			}
		}
		if allFuzzyMatch {
			tier3 = append(tier3, sh.slot)
		}
	}

	if len(tier3) > 0 {
		if len(tier3) > 1 && !isDiscovery {
			return nil, AmbiguousProfileError(query, tier3)
		}
		return tier3, nil
	}

	return nil, ProfileNotFoundError(query, ready)
}
