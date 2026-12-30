package host

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/migrations"
	"github.com/XiaoMengXinX/Floway-Go/internal/gateway/repo/sqldb"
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

func TestRepoPasskeyBindings(t *testing.T) {
	ctx := t.Context()
	db, err := sqldb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = migrations.Apply(ctx, db, migrations.Files); err != nil {
		t.Fatal(err)
	}
	repo.Init(repo.New(db, repo.Options{}))
	defer repo.Init(nil)
	fn, err := testRealm(t).run(ctx, "evaluate", `(async h=>{
 const db=h("@floway-dev/gateway-repo").getRepo();
 const {passkeys:k,passkeyChallenges:c,siteSettings:site,singleSignOn:sso,spilledFiles:files}=db;
 const equal=(a,b)=>{if(JSON.stringify(a)!==JSON.stringify(b))throw new Error(JSON.stringify([a,b]))};
 const key={id:"k",userId:2,name:"device",publicKey:"pk",counter:3,deviceType:"multiDevice",backedUp:true,transports:["usb","","usb"],aaguid:"g",createdAt:"t",lastUsedAt:null};
 equal(await k.insert(key),undefined);
 equal(await k.listAll(),[key]);
 equal(await k.listByUserId(2),[key]);
 const counts=await k.countByUserIds([9,2,9]);
 equal(counts instanceof Map,true);
 equal([...counts],[[9,0],[2,1]]);
 equal(await k.rename("k",1,"x"),null);
 equal(await k.rename("k",2,"x"),{...key,name:"x"});
 await k.recordUse("k",0,false,"now");
 equal(await k.getById("k"),{...key,name:"x",counter:0,backedUp:false,lastUsedAt:"now"});
 equal(await k.deleteByIdForUser("k",2),true);
 await db.restoreUsers({mode:"merge",users:[],externalIdentities:[],passkeys:[key]});
 equal(await k.getById("k"),key);
 equal(await k.deleteByUserId(2),1);
 const item={id:"c",kind:"authentication",userId:null,challenge:"v",rpId:"example.test",origin:"https://example.test",expiresAt:"2",createdAt:"0"};
 await c.create(item);
 equal(await c.take("c","registration","1"),null);
 equal(await c.take("c",item.kind,"1"),item);
 equal(await c.take("c",item.kind,"1"),null);
 await c.create({...item,userId:2});
 equal(await c.deleteByUserId(2),1);
 await c.create(item);
 equal(await c.deleteExpired("2"),1);
 const settings={siteName:null,publicOrigin:item.origin,offloadLargeRequestFields:false};
 await site.save(settings);
 equal(await site.get(),settings);
 const auth=await sso.get();
 equal("publicOrigin" in auth,false);
 auth.defaultGroupIds=[2,1,2];
 await sso.save(auth);
 equal(await sso.get(),auth);
 await files.stageInboundPack("file","key","request",100);
 equal(await files.claimStagedInboundPack("token","file",1),true);
})`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Call(ctx, &Function{fn.(*Reference)}, nil, ServerImport); err != nil {
		t.Fatal(err)
	}
}
