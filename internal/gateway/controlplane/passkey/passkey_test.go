package passkey_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/passkey"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const (
	rpID   = "localhost"
	origin = "http://localhost:8080"
)

func TestOptions(t *testing.T) {
	reg := passkey.RegistrationOptions(rpID, "Floway", 1, "a", []*repo.Passkey{{ID: "YWJj", Transports: []string{"internal"}}})
	login := passkey.AuthenticationOptions(rpID)
	for _, tc := range []struct {
		options *j.Object
		want    string
	}{
		{reg, `{"challenge":"%s","rp":{"name":"Floway","id":"localhost"},"user":{"id":"MQ","name":"a","displayName":"a"},"pubKeyCredParams":[{"alg":-48,"type":"public-key"},{"alg":-35,"type":"public-key"},{"alg":-8,"type":"public-key"},{"alg":-7,"type":"public-key"},{"alg":-257,"type":"public-key"}],"timeout":60000,"attestation":"none","excludeCredentials":[{"id":"YWJj","transports":["internal"],"type":"public-key"}],"authenticatorSelection":{"residentKey":"required","requireResidentKey":true,"userVerification":"preferred"},"extensions":{"credProps":true},"hints":[]}`},
		{login, `{"rpId":"localhost","challenge":"%s","allowCredentials":[],"timeout":60000,"userVerification":"preferred"}`},
	} {
		challenge, _ := tc.options.String("challenge")
		if b, ok := j.DecodeCanonicalBase64URL(challenge); !ok || len(b) != 32 {
			t.Fatalf("challenge %q", challenge)
		}
		if got, err := j.Encode(tc.options); err != nil || string(got) != fmt.Sprintf(tc.want, challenge) {
			t.Fatalf("options %s: %v", got, err)
		}
	}
}

func cbor(t *testing.T, v any) []byte {
	t.Helper()
	b, err := webauthncbor.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCeremonies(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	point, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	cose := cbor(t, map[int]any{1: 2, 3: -7, -1: 1, -2: point[1:33], -3: point[33:]})
	id := []byte("synthetic-credential")
	encode := base64.RawURLEncoding.EncodeToString
	response := func(client []byte, fields ...j.Member) *j.Object {
		inner := j.NewObject(j.M("clientDataJSON", encode(client)))
		for _, f := range fields {
			inner.Set(f.Key, f.Value)
		}
		return j.NewObject(j.M("id", encode(id)), j.M("rawId", encode(id)), j.M("type", "public-key"),
			j.M("authenticatorAttachment", "platform"), j.M("clientExtensionResults", j.NewObject()), j.M("response", inner))
	}
	rpHash := sha256.Sum256([]byte(rpID))
	regChallenge, _ := passkey.RegistrationOptions(rpID, "Floway", 1, "a", nil).String("challenge")
	client := []byte(fmt.Sprintf(`{"type":"webauthn.create","challenge":"%s","origin":"%s"}`, regChallenge, origin))
	auth := append(rpHash[:], 0x5d, 0, 0, 0, 0)
	auth = append(auth, make([]byte, 16)...)
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(id)))
	auth = append(auth, id...)
	auth = append(auth, cose...)
	attestation := cbor(t, map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": auth})
	reg := response(client, j.M("attestationObject", encode(attestation)), j.M("transports", j.NewArray("internal")))
	if _, err := passkey.VerifyRegistration(reg, regChallenge, "https://other.example", rpID); err == nil {
		t.Fatal("accepted wrong origin")
	}
	stored, err := passkey.VerifyRegistration(reg, regChallenge, origin, rpID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.ID != encode(id) || stored.DeviceType != "multiDevice" || !stored.BackedUp || stored.Counter != 0 || stored.AAGUID != "00000000-0000-0000-0000-000000000000" || !slices.Equal(stored.Transports, []string{"internal"}) {
		t.Fatalf("credential %+v", stored)
	}
	challenge, _ := passkey.AuthenticationOptions(rpID).String("challenge")
	client = []byte(fmt.Sprintf(`{"type":"webauthn.get","challenge":"%s","origin":"%s"}`, challenge, origin))
	hash := sha256.Sum256(client)
	assertion := func(flags byte, count uint32) *j.Object {
		data := binary.BigEndian.AppendUint32(append(rpHash[:], flags), count)
		digest := sha256.Sum256(append(data, hash[:]...))
		sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		return response(client, j.M("authenticatorData", encode(data)), j.M("signature", encode(sig)))
	}
	login := assertion(0x1d, 0)
	if count, backup, err := passkey.VerifyAuthentication(login, challenge, origin, rpID, stored); err != nil || count != 0 || !backup {
		t.Fatalf("zero counter: %d %t %v", count, backup, err)
	}
	next := assertion(0x09, 2)
	if count, backup, err := passkey.VerifyAuthentication(next, challenge, origin, rpID, stored); err != nil || count != 2 || backup {
		t.Fatalf("without UV: %d %t %v", count, backup, err)
	}
	badSignature := assertion(0x1d, 1)
	inner, _ := badSignature.Object("response")
	inner.Set("signature", "AQ")
	for _, tc := range []struct {
		name                  string
		response              *j.Object
		challenge, origin, rp string
		previous              int64
	}{
		{"signature", badSignature, challenge, origin, rpID, 0},
		{"challenge", login, regChallenge, origin, rpID, 0},
		{"origin", login, challenge, "https://other.example", rpID, 0},
		{"rp", login, challenge, origin, "other.example", 0},
		{"presence", assertion(0x08, 0), challenge, origin, rpID, 0},
		{"counter", next, challenge, origin, rpID, 2},
	} {
		stored.Counter = tc.previous
		if _, _, err := passkey.VerifyAuthentication(tc.response, tc.challenge, tc.origin, tc.rp, stored); err == nil || errors.Is(err, passkey.ErrMalformedPublicKey) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	stored.PublicKey = "AA=="
	_, _, err = passkey.VerifyAuthentication(login, challenge, origin, rpID, stored)
	if !errors.Is(err, passkey.ErrMalformedPublicKey) || err.Error() != "Stored passkey "+stored.ID+" has malformed publicKey" {
		t.Fatalf("stored key: %v", err)
	}
}
