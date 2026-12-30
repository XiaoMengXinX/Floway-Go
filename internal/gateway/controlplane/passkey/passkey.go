// Package passkey builds WebAuthn options and verifies browser responses.
package passkey

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/google/uuid"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

var ErrMalformedPublicKey = errors.New("malformed publicKey")

// SimpleWebAuthn 14.2.1 advertises these COSE algorithms in preference order.
var parameters = []protocol.CredentialParameter{
	{Type: protocol.PublicKeyCredentialType, Algorithm: -48},
	{Type: protocol.PublicKeyCredentialType, Algorithm: -35},
	{Type: protocol.PublicKeyCredentialType, Algorithm: -8},
	{Type: protocol.PublicKeyCredentialType, Algorithm: -7},
	{Type: protocol.PublicKeyCredentialType, Algorithm: -257},
}

func challenge() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func RegistrationOptions(rpID, rpName string, userID int64, username string, existing []*repo.Passkey) *j.Object {
	params := j.NewArray()
	for _, p := range parameters {
		params.Append(j.NewObject(j.M("alg", j.Int(int64(p.Algorithm))), j.M("type", string(p.Type))))
	}
	exclude := j.NewArray()
	for _, key := range existing {
		transports := j.NewArray()
		for _, transport := range key.Transports {
			transports.Append(transport)
		}
		exclude.Append(j.NewObject(j.M("id", key.ID), j.M("transports", transports), j.M("type", "public-key")))
	}
	id := base64.RawURLEncoding.EncodeToString(strconv.AppendInt(nil, userID, 10))
	return j.NewObject(
		j.M("challenge", challenge()),
		j.M("rp", j.NewObject(j.M("name", rpName), j.M("id", rpID))),
		j.M("user", j.NewObject(j.M("id", id), j.M("name", username), j.M("displayName", username))),
		j.M("pubKeyCredParams", params),
		j.M("timeout", j.Int(60000)),
		j.M("attestation", "none"),
		j.M("excludeCredentials", exclude),
		j.M("authenticatorSelection", j.NewObject(
			j.M("residentKey", "required"), j.M("requireResidentKey", true), j.M("userVerification", "preferred"),
		)),
		j.M("extensions", j.NewObject(j.M("credProps", true))),
		j.M("hints", j.NewArray()),
	)
}

func AuthenticationOptions(rpID string) *j.Object {
	return j.NewObject(j.M("rpId", rpID), j.M("challenge", challenge()), j.M("allowCredentials", j.NewArray()),
		j.M("timeout", j.Int(60000)), j.M("userVerification", "preferred"))
}

func responseBytes(response *j.Object) ([]byte, error) {
	if response.Field("id") != response.Field("rawId") {
		return nil, errors.New("credential ID mismatch")
	}
	return j.Encode(response)
}

func VerifyRegistration(response *j.Object, challenge, origin, rpID string) (*repo.Passkey, error) {
	data, err := responseBytes(response)
	if err != nil {
		return nil, err
	}
	parsed, err := protocol.ParseCredentialCreationResponseBytes(data)
	if err != nil {
		return nil, err
	}
	if parsed.Response.CollectedClientData.Origin != origin {
		return nil, errors.New("unexpected origin")
	}
	_, err = parsed.Verify(challenge, rpID, []string{origin}, nil, nil, protocol.TopOriginExplicitVerificationMode,
		false, false, true, nil, parameters, protocol.AttestationPolicy{}, protocol.SignaturePolicy{})
	if err != nil {
		return nil, err
	}
	auth := parsed.Response.AttestationObject.AuthData
	aaguid, err := uuid.FromBytes(auth.AttData.AAGUID)
	if err != nil {
		return nil, err
	}
	deviceType := "singleDevice"
	if auth.Flags.HasBackupEligible() {
		deviceType = "multiDevice"
	}
	return &repo.Passkey{
		ID:        base64.RawURLEncoding.EncodeToString(auth.AttData.CredentialID),
		PublicKey: base64.RawURLEncoding.EncodeToString(auth.AttData.CredentialPublicKey),
		Counter:   int64(auth.Counter), DeviceType: deviceType, BackedUp: auth.Flags.HasBackupState(),
		Transports: append([]string{}, parsed.Raw.AttestationResponse.Transports...), AAGUID: aaguid.String(),
	}, nil
}

func VerifyAuthentication(response *j.Object, challenge, origin, rpID string, stored *repo.Passkey) (counter int64, backedUp bool, err error) {
	key, ok := j.DecodeCanonicalBase64URL(stored.PublicKey)
	if !ok {
		return 0, false, fmt.Errorf("Stored passkey %s has %w", stored.ID, ErrMalformedPublicKey)
	}
	data, err := responseBytes(response)
	if err != nil {
		return 0, false, err
	}
	parsed, err := protocol.ParseCredentialRequestResponseBytes(data)
	if err != nil {
		return 0, false, err
	}
	if parsed.Response.CollectedClientData.Origin != origin {
		return 0, false, errors.New("unexpected origin")
	}
	err = parsed.Verify(challenge, rpID, "", []string{origin}, nil, nil, protocol.TopOriginExplicitVerificationMode,
		false, false, true, key, protocol.SignaturePolicy{})
	if err != nil {
		return 0, false, err
	}
	auth := parsed.Response.AuthenticatorData
	counter = int64(auth.Counter)
	if (counter > 0 || stored.Counter > 0) && counter <= stored.Counter {
		return 0, false, errors.New("credential counter did not advance")
	}
	return counter, auth.Flags.HasBackupState(), nil
}
