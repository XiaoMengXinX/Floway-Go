// Package shared contains the account and input helpers used by control-plane routes.
package shared

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"
	"sync"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

const (
	iterations         = 100000
	saltBytes          = 16
	hashBits           = 256
	PasswordHashScheme = "pbkdf2-sha256"
	base62             = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
)

func deriveBits(plaintext string, salt []byte, rounds int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, jsonx.ToWellFormed(plaintext), salt, rounds, hashBits/8)
}

func HashPassword(plaintext string, random func([]byte) error) (string, error) {
	salt := make([]byte, saltBytes)
	if random == nil {
		rand.Read(salt)
	} else if err := random(salt); err != nil {
		return "", err
	}
	hash, err := deriveBits(plaintext, salt, iterations)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s$%d$%s$%s", PasswordHashScheme, iterations, base64.StdEncoding.EncodeToString(salt), base64.StdEncoding.EncodeToString(hash)), nil
}

func VerifyPassword(plaintext, encoded string) (bool, error) {
	parts := strings.SplitN(encoded, "$", 5)
	if len(parts) != 4 || parts[0] != PasswordHashScheme {
		return false, nil
	}
	rounds := zodx.ToNumber(parts[1])
	if !(rounds >= 1000 && rounds <= 10000000) {
		return false, nil
	}
	salt, err := jsonx.DecodeForgivingBase64(parts[2])
	if err != nil {
		return false, nil
	}
	expected, err := jsonx.DecodeForgivingBase64(parts[3])
	if err != nil || len(expected) != hashBits/8 {
		return false, nil
	}
	actual, err := deriveBits(plaintext, salt, int(rounds))
	if err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(actual, expected) == 1, nil
}

var dummyHash = sync.OnceValues(func() (string, error) { return HashPassword("", nil) })

func DummyPasswordHash() (string, error) { return dummyHash() }

func randomBase62() string {
	var token [20]byte
	var buf [32]byte
	for n := 0; ; {
		rand.Read(buf[:])
		for _, b := range buf {
			// Reject the incomplete final block to keep each character equiprobable.
			if int(b) >= 256-256%len(base62) {
				continue
			}
			token[n] = base62[int(b)%len(base62)]
			n++
			if n == len(token) {
				return string(token[:])
			}
		}
	}
}

func GenerateAPIKeyToken() string { return "sk-" + randomBase62() + "T3BlbkFJ" + randomBase62() }
