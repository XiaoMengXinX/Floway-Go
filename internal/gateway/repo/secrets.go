package repo

import (
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"regexp"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// SeedAdminUserID is the administrator that the migrations create.
const SeedAdminUserID = 1

// ServerSecretDomain is what a key derived from a server secret is for.
type ServerSecretDomain string

const (
	AffinityDomain         ServerSecretDomain = "affinity"
	ResponsesContentDomain ServerSecretDomain = "responses-content"
	SidecarDomain          ServerSecretDomain = "sidecar"
)

const (
	serverSecretBytes            = 32
	serverSecretSubkeyBytes      = 32
	serverSecretHKDFSalt         = "floway:server-secret:v1"
	serverSecretDomainInfoPrefix = "floway:server-secret:subkey:v1:"
)

var serverSecretPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ParseServerSecret validates a server secret. The error names field.
func ParseServerSecret(value, field string) (string, error) {
	if !serverSecretPattern.MatchString(value) {
		return "", jsonx.TypeErrorf("%s must be exactly 64 lowercase hexadecimal characters", field)
	}
	return value, nil
}

// DeriveServerSecretSubkey returns the 32-byte key of a domain.
func DeriveServerSecretSubkey(secret string, domain ServerSecretDomain) ([]byte, error) {
	if _, err := ParseServerSecret(secret, "serverSecret"); err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(secret)
	if err != nil {
		return nil, err
	}
	return hkdf.Key(sha256.New, key, []byte(serverSecretHKDFSalt), serverSecretDomainInfoPrefix+string(domain), serverSecretSubkeyBytes)
}

// GenerateServerSecret returns a random secret for a new API key.
func GenerateServerSecret() string {
	secret, _ := randomHex(rand.Reader, serverSecretBytes) // never fails
	return secret
}

// GenerateSessionToken returns a random session id.
func GenerateSessionToken() string {
	token, _ := randomHex(rand.Reader, sessionTokenBytes) // never fails
	return token
}

const sessionTokenBytes = 32
