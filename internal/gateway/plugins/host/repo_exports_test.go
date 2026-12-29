package host

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
)

func TestRepoStoreHandles(t *testing.T) {
	t.Parallel()
	db := repo.New(nil, repo.Options{})
	got, err := testRealm(t).run(t.Context(), "inspect", stores(db), `db=>{
		const {singleSignOn,externalIdentities}=db;
		return [singleSignOn,externalIdentities,Object.keys(singleSignOn).length,Object.keys(externalIdentities).length]
	}`)
	if err != nil {
		t.Fatal(err)
	}
	values := asArray(got)
	if values.At(0) != (goHandle{db.SingleSignOn}) || values.At(1) != (goHandle{db.ExternalIdentities}) {
		t.Fatal("repo handles did not round-trip")
	}
	if values.At(2) != num(0) || values.At(3) != num(0) {
		t.Fatal("repo handles must be opaque")
	}
}
