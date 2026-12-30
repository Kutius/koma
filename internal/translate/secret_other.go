//go:build !windows

package translate

import "strings"

// ProtectSecret encodes a sensitive API key before persistence on non-Windows hosts
// without triggering interactive OS keychain modals or requiring CGO.
func ProtectSecret(plain string) string {
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return ""
	}
	return obfuscateSecret(plain)
}

// UnprotectSecret decodes a persisted secret back into memory.
func UnprotectSecret(stored string) string {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return ""
	}
	if strings.HasPrefix(stored, obfPrefix) {
		return deobfuscateSecret(stored)
	}
	if strings.HasPrefix(stored, "dpapi:") {
		return ""
	}
	return stored
}
