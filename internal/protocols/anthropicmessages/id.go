package anthropicmessages

import (
	"crypto/rand"
	"encoding/hex"
)

// IDPrefix says what an ID belongs to.
type IDPrefix string

const (
	MessageID IDPrefix = "msg"
	RequestID IDPrefix = "req"
)

// GenerateID returns a new random ID such as msg_0123456789abcdef01234567.
func GenerateID(prefix IDPrefix) string {
	var random [12]byte
	rand.Read(random[:])
	return formatID(prefix, random)
}

func formatID(prefix IDPrefix, random [12]byte) string {
	return string(prefix) + "_" + hex.EncodeToString(random[:])
}
