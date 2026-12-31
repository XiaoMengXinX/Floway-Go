package accounts

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/oidc"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

const attemptSeconds = 600

type signInAttempt struct {
	oidc.Attempt
	returnTo string
}

func (a signInAttempt) destination() any {
	if a.returnTo == "" {
		return nil
	}
	return a.returnTo
}

func attemptCookie(origin, state string) *http.Cookie {
	digest := sha256.Sum256([]byte(j.ToWellFormed(state)))
	name := "floway_sign_in_" + hex.EncodeToString(digest[:8])
	secure := strings.HasPrefix(origin, "https:")
	if secure {
		name = "__Host-" + name
	}
	return &http.Cookie{Name: name, Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode}
}

func attemptCipher(secret string) (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, []byte(j.ToWellFormed(secret)), nil, "floway/oidc-sign-in-transaction/2", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (d Deps) storeTransaction(w http.ResponseWriter, c oidc.Config, a signInAttempt) error {
	gcm, err := attemptCipher(c.ClientSecret)
	if err != nil {
		return err
	}
	payload, err := j.Encode(j.NewObject(
		j.M("state", a.State), j.M("nonce", a.Nonce), j.M("codeVerifier", a.CodeVerifier),
		j.M("returnTo", a.destination()), j.M("expiresAt", j.Int(d.Now()+attemptSeconds*1000)),
	))
	if err != nil {
		return err
	}
	cookie := attemptCookie(c.PublicOrigin, a.State)
	cookie.MaxAge = attemptSeconds
	cookie.Value = base64.RawURLEncoding.EncodeToString(gcm.Seal(nil, nil, payload, nil))
	http.SetCookie(w, cookie)
	return nil
}

func (d Deps) takeTransaction(w http.ResponseWriter, r *http.Request, c oidc.Config, state string) (*signInAttempt, error) {
	cookie := attemptCookie(c.PublicOrigin, state)
	supplied, err := r.Cookie(cookie.Name)
	if err == http.ErrNoCookie {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	cookie.MaxAge = -1
	http.SetCookie(w, cookie)
	data, ok := j.DecodeCanonicalBase64URL(supplied.Value)
	if !ok || len(data) < 28 {
		return nil, nil
	}
	gcm, err := attemptCipher(c.ClientSecret)
	if err != nil {
		return nil, err
	}
	payload, err := gcm.Open(nil, nil, data, nil)
	if err != nil {
		return nil, nil
	}
	parsed, err := j.Parse(string(payload))
	if err != nil {
		return nil, err
	}
	obj, _ := parsed.(*j.Object)
	if obj.Field("state") != state {
		return nil, nil
	}
	expiry, _ := obj.Number("expiresAt")
	if float64(d.Now()) >= expiry.Float64() {
		return nil, nil
	}
	nonce, _ := obj.String("nonce")
	verifier, _ := obj.String("codeVerifier")
	dest, _ := obj.String("returnTo")
	return &signInAttempt{oidc.Attempt{State: state, Nonce: nonce, CodeVerifier: verifier}, contracts.ParseReturnTo(dest)}, nil
}
