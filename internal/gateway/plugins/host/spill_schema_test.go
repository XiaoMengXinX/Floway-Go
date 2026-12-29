package host

import (
	_ "embed"
	"testing"

	plugins "github.com/XiaoMengXinX/Floway-Go/internal/gateway/plugins/runtime"
)

//go:embed testdata/spill_schemas.json
var spillSchemas string

//go:embed testdata/spill_aliases.json
var spillAliases string

func TestSpillSchemaExports(t *testing.T) {
	ctx := t.Context()
	module, err := testRealm(t).load(ctx, "file:///spill-schema/index.mjs", plugins.LoadOptions{
		PluginID: "spill-schema", HostImport: ServerImport,
		Source: `export default resolve=>({
 setup({schemas,aliases}){
  const root={},seen=new Map(),actual={};
  for(const name of ["anthropic-messages","gemini-generate-content","openai-chat-completions","openai-images","openai-responses"]){
   for(const [key,value] of Object.entries(resolve("@floway-dev/protocols/"+name))){
    if(key.endsWith("_SPILL_SCHEMA"))root[key]=value
   }
  }
  if(JSON.stringify(root)!==schemas)throw Error("schema contents or order differ: "+JSON.stringify(root));
  function visit(value,path){
   if(typeof value!=="object")return;
   if(seen.has(value)){actual[path]=seen.get(value);return}
   seen.set(value,path);
   for(const [k,v] of Object.entries(value))visit(v,path+"."+k)
  }
  visit(root,"root");
  if(JSON.stringify(actual)!==JSON.stringify(JSON.parse(aliases)))throw Error("schema aliases differ: "+JSON.stringify(actual))
 }
})`,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := module.Setup(ctx, object("schemas", spillSchemas, "aliases", spillAliases)); err != nil {
		t.Fatal(err)
	}
}
