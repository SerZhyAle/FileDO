package sessionhost

import (
	"sort"
	"strings"

	"filedo/cmdmask"
)

const (
	redactMark          = "***"
	minExtraSecretBytes = 4
)

// RedactText replaces any explicit extraSecrets (length >= 4, matched longest
// first) and then applies cmdmask.Mask to hide recognized credentials.
func RedactText(s string, extraSecrets ...string) string {
	if s == "" {
		return s
	}
	if len(extraSecrets) > 0 {
		sorted := normalizeSecrets(extraSecrets)
		for _, v := range sorted {
			s = strings.ReplaceAll(s, v, redactMark)
		}
	}
	return cmdmask.Mask(s)
}

// SecretValuesFromEnv returns deduplicated environment values whose variable
// names match cmdmask.SensitiveName, sorted longest-first for safe redaction.
// Values shorter than 4 bytes are skipped so ordinary words are not corrupted.
func SecretValuesFromEnv(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	var values []string
	for k, v := range env {
		if !cmdmask.SensitiveName(k) || len(v) < minExtraSecretBytes {
			continue
		}
		values = append(values, v)
	}
	return normalizeSecrets(values)
}

// Redacted returns a copy of info with every string field masked via RedactText.
func (info SessionInfo) Redacted(extraSecrets ...string) SessionInfo {
	secrets := normalizeSecrets(extraSecrets)
	info.ID = RedactText(info.ID, secrets...)
	info.Profile = RedactText(info.Profile, secrets...)
	info.Program = RedactText(info.Program, secrets...)
	info.Model = RedactText(info.Model, secrets...)
	info.Cwd = RedactText(info.Cwd, secrets...)
	info.Title = RedactText(info.Title, secrets...)
	info.StopReason = RedactText(info.StopReason, secrets...)
	info.ParentSessionID = RedactText(info.ParentSessionID, secrets...)
	info.LogPath = RedactText(info.LogPath, secrets...)
	info.AgentID = RedactText(info.AgentID, secrets...)
	info.Project = RedactText(info.Project, secrets...)
	info.Ticket = RedactText(info.Ticket, secrets...)
	info.PauseMsgID = RedactText(info.PauseMsgID, secrets...)
	info.PauseSender = RedactText(info.PauseSender, secrets...)
	return info
}

// RedactSessionList returns a copy of list with every SessionInfo redacted.
func RedactSessionList(list []SessionInfo, extraSecrets ...string) []SessionInfo {
	if len(list) == 0 {
		return nil
	}
	secrets := normalizeSecrets(extraSecrets)
	out := make([]SessionInfo, len(list))
	for i, item := range list {
		out[i] = item.Redacted(secrets...)
	}
	return out
}

func normalizeSecrets(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, v := range values {
		if len(v) < minExtraSecretBytes {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}
