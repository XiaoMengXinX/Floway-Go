package host

import "testing"

const passkeyOwnerFixture = `
 const {passkeys:k,passkeyChallenges:c}=api.getRepo();
 const key={id:"key",userId:0,name:"sample",publicKey:"pk",counter:0,deviceType:"multiDevice",backedUp:false,transports:[],aaguid:"g",createdAt:"t",lastUsedAt:null};
 const challenge={id:"c",kind:"registration",userId:0,challenge:"v",rpId:"example.test",origin:"https://example.test",expiresAt:"2",createdAt:"0"};
`

func TestRepoPasskeyOwnerMatch(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, passkeyOwnerFixture+`
 await k.insert(key);
 await c.create(challenge);
 eq([...await k.countByUserIds([0.5,0,0.5,-1.5,0])],[[0.5,0],[0,1],[-1.5,0]]);
 eq(await k.listByUserId(0.5),[]);
 eq(await k.rename(key.id,0.5,"changed"),null);
 eq(await k.deleteByIdForUser(key.id,0.5),false);
 eq(await k.deleteByUserId(0.5),0);
 eq(await c.deleteByUserId(0.5),0);
 eq(await k.getById(key.id),key);
 eq(await c.take(challenge.id,challenge.kind,"1"),challenge);
 eq(await k.deleteByUserId(0),1);
 `)
}

func TestRepoPasskeyOwnerWrites(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, passkeyOwnerFixture+`
 const rejected=p=>p.then(()=>false,e=>e instanceof RangeError);
 eq(await rejected(k.insert({...key,userId:0.5})),true);
 eq(await rejected(c.create({...challenge,userId:0.5})),true);
 eq(await k.listAll(),[]);
 eq(await c.take(challenge.id,challenge.kind,"1"),null);
 `)
}

func TestRepoSingleSignOnGroupIDs(t *testing.T) {
	initRepoFixture(t)
	runRepoScript(t, `
 const s=api.getRepo().singleSignOn;
 const settings={...await s.get(),defaultGroupIds:[2**53,1,1e30,2**53]};
 await s.save(settings);
 eq(await s.get(),settings);
 let ids;
 const db=new api.SqlRepo({prepare(){return {bind(...args){ids=args[6];return this},run(){return {meta:{changes:1}}}}}});
 await db.singleSignOn.save({...settings,defaultGroupIds:[0.5,0,2**53]});
 eq(ids,"[0.5,0,9007199254740992]");
 `)
}
