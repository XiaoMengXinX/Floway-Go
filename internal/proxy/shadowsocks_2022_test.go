package proxy

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func TestSS2022RejectsStaleHeaderBeforePayload(t *testing.T) {
	method := shadowsocks2022Ciphers["2022-blake3-aes-128-gcm"]
	key := make([]byte, method.keyBytes)
	requestSalt := bytes.Repeat([]byte{1}, method.keyBytes)
	responseSalt := bytes.Repeat([]byte{2}, method.keyBytes)
	sender := shadowsocks2022Sequence(method, key, responseSalt)
	header := binary.BigEndian.AppendUint64([]byte{responseHeaderType}, 100)
	header = binary.BigEndian.AppendUint16(append(header, requestSalt...), 1)
	input := bytes.NewReader(sender.seal(responseSalt, header))
	reader := &frameReader{exactReader: newExactReader(input, "SS2022")}
	d := newDialer(Options{sources: &sources{now: func() time.Time { return time.Unix(131, 0) }}})
	_, err := d.readShadowsocks2022Response(reader, method, key, requestSalt)
	if err == nil || err.Error() != "SS2022: response timestamp skew 31s outside ±30s window" {
		t.Fatalf("got %v", err)
	}
}
func TestRandomBytesQuota(t *testing.T) {
	d := dialer{sources: &sources{rand: bytes.NewReader(make([]byte, 65536))}}
	if _, err := d.randomBytes(65537); err != (quotaExceededError{}) {
		t.Fatal(err)
	}
	if b, err := d.randomBytes(65536); err != nil || len(b) != 65536 {
		t.Fatal(len(b), err)
	}
}
