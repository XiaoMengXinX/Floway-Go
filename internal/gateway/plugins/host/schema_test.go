package host

import (
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
	"github.com/XiaoMengXinX/Floway-Go/internal/testvec"
)

func TestPluginSchemaComposition(t *testing.T) {
	ctx := t.Context()
	mod, err := testRealm(t).load(ctx, "file:///schema/index.mjs", plugins.LoadOptions{
		PluginID: "schema", HostImport: ServerImport,
		Source: `export default resolve=>({async setup(){
 const {z}=resolve("zod"),cp=resolve("@floway-dev/upstream-control-plane");
 const record={id:"up",kind:"demo",config:{},state:null,extra:1};
 const schema=cp.recordOnlyBody.extend({
  url:z.string().url().transform(async u=>new URL(u).hostname),
  hue:cp.upstreamHueSchema.min(1)
 });
 const parsed=await schema.parseAsync({record,url:"https://example.org",hue:5,drop:true});
 if(parsed.url!=="example.org"||parsed.record.extra!==1||"drop" in parsed)throw Error("unexpected output");
 const invalid=await schema.safeParseAsync({record,url:"x",hue:0});
 if(invalid.success||!(invalid.error instanceof z.ZodError)||invalid.error.issues.map(i=>i.path.join(".")).join()!=="url,hue")throw Error(String(invalid.error));
 const missing=cp.recordOnlyBody.safeParse({record:{id:"up",kind:"demo",config:{}}});
 if(missing.success||missing.error.issues[0].path.join(".")!=="record.state")throw Error("state should be required");
 if(!cp.oauthAuthorizeUrlBody.safeParse({record,challenge:"x",state:"s"}).success)throw Error("oauth envelope");
}})`})
	if err != nil {
		t.Fatal(err)
	}
	if err = mod.Setup(ctx, object()); err != nil {
		t.Fatal(err)
	}
}

// The SDK exposes composable Zod objects as well as their validation behavior.
func TestPluginControlPlaneSchemas(t *testing.T) {
	ctx := t.Context()
	mod, err := testRealm(t).load(ctx, "file:///control-schemas/index.mjs", plugins.LoadOptions{
		PluginID: "control-schemas", HostImport: ServerImport,
		Source: `export default resolve=>({setup(){},parse(name,value){
 const schema=resolve("@floway-dev/upstream-control-plane")[name];
 const result=schema.safeParse(value);
 return result.success?result:{success:false,issues:result.error.issues,errorMessage:result.error.message}
}})`})
	if err != nil {
		t.Fatal(err)
	}
	parse, err := mod.Value(ctx, "parse")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"modelEndpointsSchema", "generationSchema", "limitsSchema", "upstreamModelSchema",
		"proxyFallbackListSchema", "modelPrefixSchema", "upstreamHueSchema", "optionOverridesSchema",
		"disabledPublicModelIdsSchema", "recordOnlyBody", "upstreamRecordEnvelope", "oauthAuthorizeUrlBody",
	} {
		testvec.RunFile(t, "../../../upstreams/core/controlplane/testdata/vectors/"+name+".json", testvec.Options{}, func(c *testvec.Case) {
			result, err := Call(c.Context(), parse, nil, name, c.JSArg(0))
			if err != nil {
				c.Fatal(err)
			}
			c.CheckJS(result)
		})
	}
}
