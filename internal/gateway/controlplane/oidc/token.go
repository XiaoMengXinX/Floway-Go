package oidc

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/zodx"
)

type keyCache struct {
	sync.Mutex
	fetched time.Time
	set     *j.Array
}

func matches(key *j.Object, h jose.Header) bool {
	if h.KeyID != "" && key.Field("kid") != h.KeyID || key.Has("alg") && key.Field("alg") != h.Algorithm || key.Has("use") && key.Field("use") != "sig" {
		return false
	}
	if key.Has("key_ops") {
		ops, _ := key.Array("key_ops")
		if !includes(ops, "verify") {
			return false
		}
	}
	switch h.Algorithm {
	case "EdDSA":
		return key.Field("kty") == "OKP" && key.Field("crv") == "Ed25519"
	case "ES256":
		return key.Field("kty") == "EC" && key.Field("crv") == "P-256"
	case "ES384":
		return key.Field("kty") == "EC" && key.Field("crv") == "P-384"
	case "ES512":
		return key.Field("kty") == "EC" && key.Field("crv") == "P-521"
	default:
		return key.Field("kty") == "RSA"
	}
}

func (p *provider) signingKey(ctx context.Context, h jose.Header) (*j.Object, error) {
	k := &p.keys
	k.Lock()
	defer k.Unlock()
	for {
		if k.set == nil {
			obj, err := request(ctx, endpoint(p.metadata, "jwks_uri"), httpx.FetchInit{Method: "GET"})
			if err != nil {
				return nil, err
			}
			set, ok := obj.Array("keys")
			if !ok {
				return nil, errors.New("invalid JSON Web Key Set")
			}
			k.set, k.fetched = set, time.Now()
		}
		var found *j.Object
		for _, item := range k.set.All() {
			key, _ := item.(*j.Object)
			if matches(key, h) {
				if found != nil {
					return nil, errors.New("multiple applicable keys found in the JSON Web Key Set")
				}
				found = key
			}
		}
		if found != nil {
			return found, nil
		}
		if time.Since(k.fetched) < time.Minute {
			return nil, errors.New("no applicable key found in the JSON Web Key Set")
		}
		k.set = nil
	}
}

var algorithms = []jose.SignatureAlgorithm{
	jose.RS256, jose.RS384, jose.RS512, jose.PS256, jose.PS384, jose.PS512,
	jose.ES256, jose.ES384, jose.ES512, jose.EdDSA,
}

func (p *provider) verify(ctx context.Context, raw, clientID, nonce string) (*j.Object, error) {
	signed, err := jose.ParseSignedCompact(raw, algorithms)
	if err != nil {
		return nil, errors.New("invalid ID token JWS")
	}
	h := signed.Signatures[0].Protected
	allowed, advertised := p.metadata.Array(signingAlgorithms)
	if advertised && !includes(allowed, h.Algorithm) || !advertised && h.Algorithm != "RS256" {
		return nil, errors.New("unexpected ID token signing algorithm")
	}
	if _, ok := h.ExtraHeaders["crit"]; ok {
		return nil, errors.New("unexpected critical JWT header")
	}
	// Reject invalid claims before retrieving keys. Only return them after verification.
	claims, err := parseObject(signed.UnsafePayloadWithoutVerification())
	if err != nil {
		return nil, err
	}
	if err = checkClaims(claims, p.metadata.Field("issuer"), clientID, nonce); err != nil {
		return nil, err
	}
	obj, err := p.signingKey(ctx, h)
	if err != nil {
		return nil, err
	}
	data, err := j.Encode(obj)
	if err != nil {
		return nil, err
	}
	var key jose.JSONWebKey
	if err = key.UnmarshalJSON(data); err != nil || !key.IsPublic() {
		return nil, errors.New("invalid public signing key")
	}
	if _, err = signed.Verify(key.Key); err != nil {
		return nil, fmt.Errorf("ID token signature verification failed: %w", err)
	}
	return claims, nil
}

func checkClaims(c *j.Object, issuer j.Value, clientID, nonce string) error {
	if c.Field("iss") != issuer {
		return errors.New("unexpected ID token issuer")
	}
	if _, ok := c.String("sub"); !ok {
		return errors.New("invalid ID token subject")
	}
	aud, array := c.Array("aud")
	if array && !includes(aud, clientID) || !array && c.Field("aud") != clientID {
		return errors.New("unexpected ID token audience")
	}
	if array && aud.Len() > 1 {
		if !c.Has("azp") {
			return &oauthError{"OperationProcessingError", `ID Token "aud" (audience) claim includes additional untrusted audiences`}
		}
		if c.Field("azp") != clientID {
			return &oauthError{"OperationProcessingError", `unexpected ID Token "azp" (authorized party) claim value`}
		}
	}
	const tolerance = 30
	now := float64(time.Now().Unix())
	exp, ok := c.Number("exp")
	if !ok || exp.Float64() <= now-tolerance {
		return errors.New("invalid or expired ID token")
	}
	if _, ok := c.Number("iat"); !ok {
		return errors.New("invalid ID token issued-at time")
	}
	if c.Has("nbf") {
		nbf, ok := c.Number("nbf")
		if !ok || nbf.Float64() > now+tolerance {
			return errors.New("ID token is not yet valid")
		}
	}
	if c.Has("auth_time") {
		auth, ok := c.Number("auth_time")
		if !ok || auth.Float64() < 0 {
			return errors.New("invalid ID token authentication time")
		}
	}
	if c.Field("nonce") != nonce {
		return errors.New("unexpected ID token nonce")
	}
	return nil
}

// oauth4webapi applies JavaScript parseFloat to non-number expires_in values.
var expiresPrefix = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?`)

func checkExpiresIn(value j.Value) error {
	var seconds float64
	if n, ok := value.(j.Number); ok {
		seconds = n.Float64()
	} else {
		text, err := zodx.ToString(value)
		if err != nil {
			return err
		}
		prefix := expiresPrefix.FindString(j.Trim(text))
		seconds, err = strconv.ParseFloat(prefix, 64)
		if err != nil {
			seconds = math.NaN()
		}
	}
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return &oauthError{"OperationProcessingError", `"response" body "expires_in" property must be a number`}
	}
	if seconds < 0 {
		return &oauthError{"OperationProcessingError", `"response" body "expires_in" property must be a non-negative number`}
	}
	return nil
}

func (p *provider) identity(ctx context.Context, tokens *j.Object, clientID, nonce string) (ProviderAccount, error) {
	access, _ := tokens.String("access_token")
	kind, _ := tokens.String("token_type")
	raw, _ := tokens.String("id_token")
	if access == "" || raw == "" || !strings.EqualFold(kind, "bearer") && !strings.EqualFold(kind, "dpop") {
		return ProviderAccount{}, errors.New("invalid token response")
	}
	for _, name := range []string{"refresh_token", "scope"} {
		if tokens.Has(name) {
			if v, _ := tokens.String(name); v == "" {
				return ProviderAccount{}, fmt.Errorf("invalid %s in token response", name)
			}
		}
	}
	if value, ok := tokens.Get("expires_in"); ok {
		if err := checkExpiresIn(value); err != nil {
			return ProviderAccount{}, err
		}
	}
	claims, err := p.verify(ctx, raw, clientID, nonce)
	if err != nil {
		return ProviderAccount{}, err
	}
	sub, _ := claims.String("sub")
	if sub == "" {
		return ProviderAccount{}, errors.New("the ID token has an empty subject")
	}
	iss, _ := claims.String("iss")
	account := ProviderAccount{Issuer: iss, Subject: sub, IDTokenClaims: claims}
	for _, field := range []string{"preferred_username", "email"} {
		value, _ := claims.String(field)
		if name := j.Trim(value); name != "" {
			account.PreferredUsername = &name
			break
		}
	}
	for _, field := range []string{"email", "preferred_username"} {
		if value, ok := claims.String(field); ok {
			if parsed, err := zodx.Parse(ctx, schemas.EmailSchema, value); err == nil {
				email := parsed.(string)
				account.Email = &email
				break
			}
		}
	}
	return account, nil
}
