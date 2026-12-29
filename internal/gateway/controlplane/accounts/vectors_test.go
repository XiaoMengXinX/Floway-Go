package accounts_test

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/accounts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/cptest"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestVectors(t *testing.T) {
	handlers := testvec.Handlers{}
	for _, file := range []string{
		"authLogin", "authLogout", "authMe", "changeOwnPassword", "createKey", "createUser",
		"deleteKey", "deleteUser", "getUserDirectory", "listKeys", "listUsers", "releaseRemovedUser", "rotateKey",
		"updateKey", "updateOwnEmail", "updateOwnPreferences", "updateUser", "writeFailures",
	} {
		handlers[file] = func(c *testvec.Case) {
			s := cptest.New(c)
			calls := 0
			token := func() string {
				calls++
				return s.Token()
			}
			accounts.Register(s.Mux, accounts.Deps{
				Repo: s.Repo, Now: s.Now, UUID: s.UUID, Random: s.Random,
				Token: token, NotifyDisabled: s.NotifyDisabled,
			})
			s.Run(c)
			if c.Raw.Field("fixedTokens") == true && calls != 5 {
				c.Fatalf("generated %d tokens during repeated collisions, want 5", calls)
			}
		}
	}
	testvec.RunWith(t, testvec.Options{Markers: cptest.Markers}, handlers)
}
