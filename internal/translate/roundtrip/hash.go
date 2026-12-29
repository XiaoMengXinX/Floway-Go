package roundtrip

import (
	"crypto/sha256"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

// HashContent returns the first eight bytes of the SHA-256 of a text in
// UTF-16LE. Lone surrogates are hashed as they are.
func HashContent(text string) []byte {
	const chunk = 4096
	hash := sha256.New()
	encoded := make([]byte, 0, 2*(chunk+1))
	for text != "" {
		var head string
		head, text = jsonx.CutUTF16(text, chunk)
		encoded = encoded[:0]
		for _, unit := range jsonx.UTF16Units(head) {
			encoded = append(encoded, byte(unit), byte(unit>>8))
		}
		hash.Write(encoded)
	}
	return hash.Sum(nil)[:8]
}
