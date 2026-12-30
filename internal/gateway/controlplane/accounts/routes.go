// Package accounts serves dashboard login, user management and personal API keys.
package accounts

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/routing"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/schemas"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/dump"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/runtime"
	j "github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type Deps struct {
	Resolvers      gwruntime.Resolvers
	Repo           *repo.Repo
	Now            func() int64
	UUID           func() string
	Random         func([]byte) error
	Token          func() string
	NotifyDisabled func(context.Context, string, string)
}

func Register(m *routing.Mux, d Deps) {
	if d.Now == nil {
		d.Now = func() int64 { return time.Now().UnixMilli() }
	}
	if d.UUID == nil {
		d.UUID = uuid.NewString
	}
	if d.Token == nil {
		d.Token = shared.GenerateAPIKeyToken
	}
	if d.NotifyDisabled == nil {
		d.NotifyDisabled = dump.NotifyDisabledBestEffort
	}

	m.Public("POST", "/auth/login", routing.JSON(schemas.AuthLoginBody, d.authLogin))
	m.Public("GET", "/auth/oidc/start", d.StartOIDC)
	m.Public("POST", "/auth/oidc/complete", routing.JSON(schemas.OIDCCompleteBody, d.CompleteOIDC))
	m.Public("POST", "/auth/passkey/login/start", d.startPasskeyLogin)
	m.Public("POST", "/auth/passkey/login/finish", routing.JSON(schemas.PasskeyLoginFinishBody, d.finishPasskeyLogin))
	m.Auth("POST", "/auth/logout", d.authLogout)
	m.Auth("GET", "/auth/me", d.authMe)
	m.Auth("GET", "/api/keys", d.listKeys)
	m.Auth("POST", "/api/keys", routing.JSON(schemas.CreateKeyBody, d.createKey))
	m.Auth("POST", "/api/keys/:id/rotate", routing.JSON(schemas.RotateKeyBody, d.rotateKey))
	m.Auth("PATCH", "/api/keys/:id", routing.JSON(schemas.UpdateKeyBody, d.updateKey))
	m.Auth("DELETE", "/api/keys/:id", d.deleteKey)
	m.Auth("PATCH", "/api/users/me/email", routing.JSON(schemas.UpdateOwnEmailBody, d.updateOwnEmail))
	m.Auth("PATCH", "/api/users/me/password", routing.JSON(schemas.ChangeOwnPasswordBody, d.changeOwnPassword))
	m.Auth("PATCH", "/api/users/me/preferences", routing.JSON(schemas.UpdateOwnPreferencesBody, d.updateOwnPreferences))
	m.Auth("GET", "/api/users/me/passkeys", d.listPasskeys)
	m.Auth("POST", "/api/users/me/passkeys/register/start", d.startPasskeyRegistration)
	m.Auth("POST", "/api/users/me/passkeys/register/finish", routing.JSON(schemas.PasskeyRegistrationFinishBody, d.finishPasskeyRegistration))
	m.Auth("PATCH", "/api/users/me/passkeys/:id", routing.JSON(schemas.RenamePasskeyBody, d.renamePasskey))
	m.Auth("DELETE", "/api/users/me/passkeys/:id", d.deletePasskey)
	m.Admin("DELETE", "/api/users/:id/passkeys", d.clearPasskeys)
	m.Admin("GET", "/api/users", d.listUsers)
	m.Admin("GET", "/api/user-directory", d.getUserDirectory)
	m.Admin("POST", "/api/users", routing.JSON(schemas.CreateUserBody, d.createUser))
	m.Admin("PATCH", "/api/users/:id", routing.JSON(schemas.UpdateUserBody, d.updateUser))
	m.Admin("DELETE", "/api/users/:id", d.deleteUser)
	m.Admin("DELETE", "/api/users/:id/external-identity", d.releaseRemovedUser)
}

func (d Deps) isoNow() string {
	return time.UnixMilli(d.Now()).UTC().Format("2006-01-02T15:04:05.000Z")
}

func ok(w http.ResponseWriter, r *http.Request) error {
	return gwruntime.WriteJSON(w, r, 200, j.NewObject(j.M("ok", true)))
}
