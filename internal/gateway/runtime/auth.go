package gwruntime

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/platform"
)

type AuthVars struct {
	APIKey         *repo.APIKey
	User           *repo.User
	SessionID      string
	AuthMethod     string
	ClientSettings *contracts.ClientSettings
}

type authKey struct{}

// WithAuth attaches one authentication result, including on a reauthenticated WebSocket turn.
func WithAuth(ctx context.Context, auth AuthVars) context.Context {
	return context.WithValue(ctx, authKey{}, auth)
}

func authFromContext(ctx context.Context) AuthVars {
	auth, _ := ctx.Value(authKey{}).(AuthVars)
	return auth
}

func APIKeyFromContext(ctx context.Context) (*repo.APIKey, error) {
	key := authFromContext(ctx).APIKey
	if key == nil {
		return nil, errors.New("apiKeyFromContext: no API key on this request; this route must be reached via API-key auth")
	}
	return key, nil
}

func UserFromContext(ctx context.Context) (*repo.User, error) {
	user := authFromContext(ctx).User
	if user == nil {
		return nil, errors.New("userFromContext: no authenticated user on this request")
	}
	return user, nil
}

// SessionIDFromContext returns the empty string for requests without a session.
func SessionIDFromContext(ctx context.Context) string { return authFromContext(ctx).SessionID }

func AuthMethodFromContext(ctx context.Context) (string, error) {
	method := authFromContext(ctx).AuthMethod
	if method == "" {
		return "", errors.New("authMethodFromContext: no authentication method on this request")
	}
	return method, nil
}

func ClientSettingsFromContext(ctx context.Context) (*contracts.ClientSettings, error) {
	settings := authFromContext(ctx).ClientSettings
	if settings == nil {
		return nil, errors.New("clientSettingsFromContext: no client settings on this request; this route must be reached via API-key auth")
	}
	return settings, nil
}

// EffectiveUpstreamIDsFromContext returns nil for unrestricted access and an empty slice for none.
func EffectiveUpstreamIDsFromContext(ctx context.Context) []string {
	if key := authFromContext(ctx).APIKey; key != nil {
		return key.UpstreamIDs
	}
	return nil
}

type AuthFailure struct {
	Status  int
	Reason  string
	Message string
}

func denied(reason, message string) *AuthFailure {
	return &AuthFailure{http.StatusUnauthorized, reason, message}
}

func isProductionRequest() bool { return platform.EnvOr("NODE_ENV", "") == "production" }

func equalKeys(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(jsonx.ToWellFormed(a)), []byte(jsonx.ToWellFormed(b))) == 1
}

// ResolveAuthenticatedAdminKey returns nil for a rejected login.
func ResolveAuthenticatedAdminKey(ctx context.Context, db *repo.Repo, presentedKey string) (*repo.User, error) {
	if key := platform.EnvOr("ADMIN_KEY", ""); key != "" {
		if !equalKeys(key, presentedKey) {
			return nil, nil
		}
	} else if isProductionRequest() {
		return nil, nil
	}
	user, err := db.Users.GetByID(ctx, repo.SeedAdminUserID)
	if err == nil && user == nil {
		return nil, errors.New("ADMIN_KEY auth: seed admin (user 1) is missing")
	}
	return user, err
}

var dumpStreamPath = regexp.MustCompile("^/api/dump/keys/[^/]+/stream$")

func extractSessionToken(r *http.Request) string {
	if values := r.Header.Values("X-Floway-Session"); len(values) > 0 {
		return strings.Join(values, ", ")
	}
	if r.Method == http.MethodGet && dumpStreamPath.MatchString(RequestPath(r)) {
		return firstQueryValue(r.URL.RawQuery, "session")
	}
	return ""
}

func extractAPIKey(r *http.Request) string {
	if key := jsonx.Trim(firstQueryValue(r.URL.RawQuery, "key")); key != "" {
		return key
	}
	for _, name := range []string{"X-Api-Key", "X-Goog-Api-Key"} {
		if key := jsonx.Trim(joinedHeader(r.Header, name)); key != "" {
			return key
		}
	}
	auth := joinedHeader(r.Header, "Authorization")
	if len(auth) > 6 && strings.EqualFold(auth[:6], "Bearer") {
		if first, _ := utf8.DecodeRuneInString(auth[6:]); jsonx.IsSpace(first) {
			auth = auth[6:]
		}
	}
	return jsonx.Trim(auth)
}

// ResolveAuthenticatedAPIKey reloads the key, user and settings on every call.
// A credential rejection is returned separately from a storage error.
func ResolveAuthenticatedAPIKey(ctx context.Context, db *repo.Repo, rawKey string) (AuthVars, *AuthFailure, error) {
	key, err := db.APIKeys.FindByRawKey(ctx, rawKey)
	if err != nil {
		return AuthVars{}, nil, err
	}
	if key == nil {
		return AuthVars{}, denied("invalid_api_key", "Invalid API key."), nil
	}
	user, err := db.Users.GetByID(ctx, key.UserID)
	if err != nil {
		return AuthVars{}, nil, err
	}
	if user == nil {
		return AuthVars{}, denied("invalid_api_key", "Invalid API key."), nil
	}
	if !key.Enabled {
		return AuthVars{}, denied("api_key_disabled", "API key is disabled."), nil
	}
	layers, err := db.ClientSettings.GetEffectiveLayers(ctx, user.ID, key.ID)
	if err != nil {
		return AuthVars{}, nil, err
	}
	settings := contracts.ResolveClientSettings(&layers.Global, &layers.User, &layers.Key)
	return AuthVars{APIKey: key, User: user, AuthMethod: "api-key", ClientSettings: &settings}, nil, nil
}

func adminKeyLoginFailure(key string) *AuthFailure {
	if admin := platform.EnvOr("ADMIN_KEY", ""); admin != "" && equalKeys(admin, key) {
		return denied("admin_key_login_only", "ADMIN_KEY is only valid via the x-floway-admin-key header on control-plane routes or POST /auth/login (leave username blank).")
	}
	return nil
}

func authenticateAPIKey(r *http.Request, db *repo.Repo, missingMessage string) (AuthVars, *AuthFailure, error) {
	key := extractAPIKey(r)
	if key == "" {
		return AuthVars{}, denied("missing_credentials", missingMessage), nil
	}
	if failure := adminKeyLoginFailure(key); failure != nil {
		return AuthVars{}, failure, nil
	}
	return ResolveAuthenticatedAPIKey(r.Context(), db, key)
}

func dataPlaneCredentialKey(r *http.Request) (string, *AuthFailure) {
	if joinedHeader(r.Header, "X-Floway-Session") != "" {
		return "", denied("session_not_allowed", "Session tokens are only valid on dashboard routes; data-plane requests must use an API key.")
	}
	if len(r.Header.Values("X-Floway-Admin-Key")) > 0 {
		return "", denied("admin_key_not_allowed", "x-floway-admin-key is only valid on control-plane routes; data-plane requests must use an API key.")
	}
	key := extractAPIKey(r)
	if key == "" {
		return "", denied("missing_credentials", "Missing API key.")
	}
	if failure := adminKeyLoginFailure(key); failure != nil {
		return "", failure
	}
	return key, nil
}

// CheckDataPlaneCredentials reports a credential rejection that needs no repository.
func CheckDataPlaneCredentials(r *http.Request) *AuthFailure {
	_, failure := dataPlaneCredentialKey(r)
	return failure
}

// AuthenticateDataPlaneRequest returns a request with the authenticated context on success.
func AuthenticateDataPlaneRequest(r *http.Request, db *repo.Repo) (*http.Request, *AuthFailure, error) {
	key, failure := dataPlaneCredentialKey(r)
	if failure != nil {
		return nil, failure, nil
	}
	auth, failure, err := ResolveAuthenticatedAPIKey(r.Context(), db, key)
	if err != nil || failure != nil {
		return nil, failure, err
	}
	return r.WithContext(WithAuth(r.Context(), auth)), nil, nil
}

func resolveSession(ctx context.Context, db *repo.Repo, token string) (*repo.User, error) {
	session, err := db.Sessions.GetByIDAndTouch(ctx, token)
	if err != nil || session == nil {
		return nil, err
	}
	user, err := db.Users.GetByID(ctx, session.UserID)
	if err == nil && user == nil {
		_, err = db.Sessions.DeleteByID(ctx, token)
	}
	return user, err
}

func ControlPlaneAuthMiddleware(db *repo.Repo, next Handler) Handler {
	return func(w http.ResponseWriter, r *http.Request) error {
		ctx := r.Context()
		var auth AuthVars
		if token := extractSessionToken(r); token != "" {
			user, err := resolveSession(ctx, db, token)
			if err != nil {
				return err
			}
			if user == nil {
				return WriteError(w, r, http.StatusUnauthorized, "Invalid session")
			}
			auth = AuthVars{User: user, SessionID: token, AuthMethod: "session"}
		} else if keys := r.Header.Values("X-Floway-Admin-Key"); len(keys) > 0 {
			user, err := ResolveAuthenticatedAdminKey(ctx, db, strings.Join(keys, ", "))
			if err != nil {
				return err
			}
			if user == nil {
				return WriteError(w, r, http.StatusUnauthorized, "Invalid admin key")
			}
			auth = AuthVars{User: user, AuthMethod: "admin-key"}
		} else {
			result, failure, err := authenticateAPIKey(r, db, "Unauthorized")
			if err != nil {
				return err
			}
			if failure != nil {
				return WriteError(w, r, failure.Status, failure.Message)
			}
			auth = result
		}
		return next(w, r.WithContext(WithAuth(ctx, auth)))
	}
}
