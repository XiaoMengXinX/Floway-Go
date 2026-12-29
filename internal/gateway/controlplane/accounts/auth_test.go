package accounts

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/controlplane/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
)

func TestSessionCapabilitiesStorageFailure(t *testing.T) {
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	d := Deps{Repo: repo.New(db, repo.Options{})}
	caps, err := d.sessionCapabilities(t.Context(), &repo.User{ID: 2})
	if err == nil || caps != (shared.Capabilities{}) {
		t.Fatalf("capabilities %v, error %v", caps, err)
	}
}
