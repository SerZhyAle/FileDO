package backupset

import (
	"path"
	"strings"
)

// Secret screening reasons recorded in SecretEntry.Reason.
const (
	SecretReasonExcludedDefault = "excluded-default"
	SecretReasonDirectFile      = "direct-file"
	SecretReasonIncludeSecret   = "include-secret"
)

// SecretEntry records one secret-looking file omitted or explicitly kept.
type SecretEntry struct {
	ItemID string `json:"itemId,omitempty"`
	Path   string `json:"path"`
	Rel    string `json:"rel,omitempty"`
	Rule   string `json:"rule"`
	Reason string `json:"reason"`
}

var envSafeNames = map[string]bool{
	".env.example":  true,
	".env.sample":   true,
	".env.template": true,
}

var secretExactBasenames = map[string]bool{
	"id_rsa":                   true,
	"id_ed25519":               true,
	"id_ecdsa":                 true,
	"id_dsa":                   true,
	".netrc":                   true,
	"_netrc":                   true,
	".npmrc":                   true,
	".pypirc":                  true,
	".dockercfg":               true,
	".git-credentials":         true,
	"credentials.json":         true,
	"master.key":               true,
	"appsettings.secrets.json": true,
	"secrets.json":             true,
	"secrets.yaml":             true,
	"secrets.yml":              true,
	"secrets.toml":             true,
}

var secretSuffixes = []string{
	".pem",
	".key",
	".p12",
	".pfx",
	".jks",
	".keystore",
	".kdbx",
	".ppk",
	".ovpn",
	".fd-key",
}

var secretBaseGlobs = []string{
	"*secret*.json",
	"*token*.json",
	"service-account*.json",
}

var secretPathSuffixes = []string{
	".aws/credentials",
	".kube/config",
}

// DetectSecret reports whether a file path matches the built-in secret-file
// screening rules and returns the rule name that matched.
func DetectSecret(fullPath, relPath string) (string, bool) {
	lowRel := normalizeRelSlash(relPath)
	lowFull := normalizeAbsSlash(fullPath)
	lowBase := ""
	if lowRel != "" {
		lowBase = path.Base(lowRel)
	} else if lowFull != "" {
		lowBase = path.Base(lowFull)
	}
	if lowBase == "" {
		return "", false
	}

	if lowBase == ".env" {
		return ".env", true
	}
	if strings.HasPrefix(lowBase, ".env.") {
		if envSafeNames[lowBase] {
			return "", false
		}
		return ".env.*", true
	}
	if secretExactBasenames[lowBase] {
		return lowBase, true
	}
	for _, sfx := range secretSuffixes {
		if strings.HasSuffix(lowBase, sfx) {
			return "*" + sfx, true
		}
	}
	for _, pat := range secretBaseGlobs {
		if ok, err := path.Match(pat, lowBase); err == nil && ok {
			return pat, true
		}
	}
	for _, p := range secretPathSuffixes {
		if lowRel == p || strings.HasSuffix(lowRel, "/"+p) || strings.HasSuffix(lowFull, "/"+p) {
			return p, true
		}
	}
	return "", false
}

// SecretScreener holds explicit secret opt-in entries (exact absolute path,
// exact item-relative path, or explicit filename).
type SecretScreener struct {
	absExact  map[string]string
	relExact  map[string]string
	baseExact map[string]string
}

// NewSecretScreener compiles explicit SecretIncludes entries.
func NewSecretScreener(includes []string) *SecretScreener {
	sc := &SecretScreener{
		absExact:  make(map[string]string),
		relExact:  make(map[string]string),
		baseExact: make(map[string]string),
	}
	for _, raw := range includes {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		sl := toSlash(trimmed)
		switch {
		case isAbsSlashPath(sl):
			norm := normalizeAbsSlash(trimmed)
			if _, exists := sc.absExact[norm]; !exists {
				sc.absExact[norm] = trimmed
			}
		case strings.Contains(sl, "/"):
			norm := normalizeRelSlash(trimmed)
			if norm != "" {
				if _, exists := sc.relExact[norm]; !exists {
					sc.relExact[norm] = trimmed
				}
			}
		default:
			norm := strings.ToLower(trimmed)
			if _, exists := sc.baseExact[norm]; !exists {
				sc.baseExact[norm] = trimmed
			}
		}
	}
	return sc
}

// IsIncluded reports whether a secret-looking file is explicitly opted in.
func (s *SecretScreener) IsIncluded(fullPath, relPath string) (string, bool) {
	if s == nil {
		return "", false
	}
	lowFull := normalizeAbsSlash(fullPath)
	if raw, ok := s.absExact[lowFull]; ok {
		return raw, true
	}
	lowRel := normalizeRelSlash(relPath)
	if lowRel != "" {
		if raw, ok := s.relExact[lowRel]; ok {
			return raw, true
		}
	}
	lowBase := ""
	if lowRel != "" {
		lowBase = path.Base(lowRel)
	} else if lowFull != "" {
		lowBase = path.Base(lowFull)
	}
	if raw, ok := s.baseExact[lowBase]; ok {
		return raw, true
	}
	return "", false
}
