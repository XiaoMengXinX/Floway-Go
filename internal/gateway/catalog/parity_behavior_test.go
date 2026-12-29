package catalog

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	ac "github.com/XiaoMengXinX/Floway-Go/internal/gateway/accesscontrol"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/contracts"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
)

type failedCatalog struct {
	blockingCatalog
	failure error
}

func (f failedCatalog) ListCatalog(context.Context, repo.CatalogFilter) (*repo.UpstreamCatalog, error) {
	<-f.started
	return nil, f.failure
}

func TestListingRejectsWhileAliasesPending(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		store := failedCatalog{blockingCatalog{make(chan string)}, errors.New("catalog failed")}
		r := Reader{Models: store, Aliases: store}
		_, err := r.LoadAddressableSurfaces(ctx, Subject{IsAdmin: true}, nil)
		if err != store.failure {
			t.Fatal(err)
		}
	})
}

func TestPublicAliasContainers(t *testing.T) {
	m := jsonx.NewObject(
		jsonx.M("kind", "generation"),
		jsonx.M("limits", jsonx.NewObject()),
		jsonx.M("endpoints", jsonx.NewObject()),
		jsonx.M("generation", jsonx.NewObject(jsonx.M("image_detail_original", true))),
		jsonx.M("pricing", jsonx.NewObject()),
	)
	models := map[string]InternalModel{"m": m}
	aliases := SynthesizeListedAliases(AliasInput{
		GatewayAddressableModelIDs: models, CallerAddressableModelIDs: models,
		Aliases: []*contracts.ModelAlias{{
			Name: "a", Kind: "generation", VisibleInModelsList: true,
			Targets: []contracts.AliasTarget{{TargetModelID: "m"}},
		}},
	})
	if len(aliases) != 1 {
		t.Fatal(aliases)
	}
	a := aliases[0]
	keys := a.Keys()
	if keys[len(keys)-2] != "generation" || keys[len(keys)-1] != "pricing" {
		t.Fatal(keys)
	}
	p, err := ToPublicModel(a)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"limits", "endpoints"} {
		if p.Field(key) == a.Field(key) {
			t.Fatal(key)
		}
	}
	if object(p, "aliasedFrom").Field("targets") == object(a, "aliasedFrom").Field("targets") {
		t.Fatal("shared targets")
	}
}

type orderedListing struct {
	blockingCatalog
	called bool
}

func (*orderedListing) ListIDsByUserID(context.Context, int64) ([]int64, error) { return nil, nil }
func (*orderedListing) ListByPrincipals(context.Context, []ac.AccessPrincipal) ([]*ac.AccessRecord, error) {
	return []*ac.AccessRecord{{AccessRecordInput: ac.AccessRecordInput{Scope: ac.AccessScope{Kind: ac.UpstreamsScope}, Values: jsonx.NewObject(jsonx.M(ac.ModelUse, true))}}}, nil
}
func (s *orderedListing) ListCatalog(context.Context, repo.CatalogFilter) (*repo.UpstreamCatalog, error) {
	s.called = true
	return nil, errors.New("catalog failed")
}

func TestUserListingWaitsForAliases(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		s := &orderedListing{blockingCatalog: blockingCatalog{make(chan string)}}
		r := Reader{Models: s, Aliases: s, Groups: s, AccessRecords: s}
		done := make(chan error, 1)
		go func() { _, err := r.LoadAddressableSurfaces(ctx, Subject{ID: 2}, nil); done <- err }()
		<-s.started
		synctest.Wait()
		if s.called {
			t.Error("catalog started before aliases completed")
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestPublicModelNestedObjects(t *testing.T) {
	endpoint, target := jsonx.NewObject(), jsonx.NewObject()
	m := jsonx.NewObject(jsonx.M("endpoints", jsonx.NewObject(jsonx.M("responses", endpoint))), jsonx.M("aliasedFrom", jsonx.NewObject(jsonx.M("targets", jsonx.NewArray(target)))))
	p, err := ToPublicModel(m)
	if err != nil {
		t.Fatal(err)
	}
	targets, _ := object(p, "aliasedFrom").Array("targets")
	if targets.At(0) != target || object(p, "endpoints").Field("responses") != endpoint {
		t.Fatal("nested objects must be shared")
	}
}
func TestPublicModelNullOptions(t *testing.T) {
	p, err := ToPublicModel(jsonx.NewObject(jsonx.M("endpoints", jsonx.NewObject()), jsonx.M("pricing", nil), jsonx.M("generation", nil)))
	if err != nil || p.Has("pricing") || p.Has("generation") {
		t.Fatal(p, err)
	}
}
