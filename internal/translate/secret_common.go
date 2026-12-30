package translate

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"strings"
)

const obfPrefix = "obf:"

func localSecretKey() [32]byte {
	host, _ := os.Hostname()
	user := os.Getenv("USER")
	if user == "" {
		user = os.Getenv("USERNAME")
	}
	return sha256.Sum256([]byte("koma-secret-v1:" + host + ":" + user))
}

func obfuscateSecret(plain string) string {
	raw := []byte(plain)
	key := localSecretKey()
	out := make([]byte, len(raw))
	for i, b := range raw {
		out[i] = b ^ key[i%len(key)]
	}
	return obfPrefix + base64.StdEncoding.EncodeToString(out)
}

func deobfuscateSecret(stored string) string {
	data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, obfPrefix))
	if err != nil || len(data) == 0 {
		return ""
	}
	key := localSecretKey()
	out := make([]byte, len(data))
	for i, b := range data {
		out[i] = b ^ key[i%len(key)]
	}
	return strings.TrimSpace(string(out))
}
