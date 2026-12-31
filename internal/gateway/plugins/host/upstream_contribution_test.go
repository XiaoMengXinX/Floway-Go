package host

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/httpx"
	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/custom"
)

func TestUpstreamContributions(t *testing.T) {
	r := testRealm(t)
	module, err := ServerImport("@floway-dev/upstream")
	if err != nil {
		t.Fatal(err)
	}
	failure := &core.UpstreamPluginDependencyUnavailableError{ContributionType: "customModelMetadata", ContributionID: "example", Message: "provider offline"}
	result, err := r.run(t.Context(), "inspect", object("module", module, "failure", failure), `({module:{getUpstreamContributionRegistry:get,UpstreamPluginDependencyUnavailableError:Dependency},failure})=>{
 const check=(value,message)=>{if(!value)throw new Error(message)};
 const missing=new Dependency("customModelMetadata","acme.absent");
 check(missing.message==='Plugin contribution "acme.absent" (customModelMetadata) is not loaded (its owning plugin may be disabled or unavailable).'&&Object.keys(missing).join()==="contributionType,contributionId,name","default error");
 check(new Dependency("x","y","").message==="","explicit empty message");
 const throws=(fn,message)=>{try{fn()}catch(e){check(e.message===message,e.message);return}throw new Error("expected "+message)};
 throws(()=>get(" \u00a0"),"Upstream contribution registry namespace must be a non-empty string.");
 const r=get("metadata"),other=get("other");
 check(r===get("metadata")&&r!==other,"namespace");
 const first={id:"one",value:()=>1},second={id:"two",value:()=>2};
 check(r.setPluginOverlay("p",[first,second]),"install");
 const entry=r.find("one");
 check(entry.pluginId==="p"&&entry.id==="one"&&entry.value===first.value&&other.find("one")===undefined,"lookup");
 check(!r.setPluginOverlay("p",[second,first])&&r.find("one")===entry,"same overlay");
 throws(()=>r.setPluginOverlay("p",[first,first]),'Plugin "p" registers duplicate "metadata" contribution "one".');
 throws(()=>r.setPluginOverlay("q",[{id:"new"},first,first]),'"metadata" contribution "one" conflicts with plugin "p".');
 check(!r.find("new")&&r.find("one")===entry,"atomic validation");
 check(!r.setPluginOverlay("p",[{id:"one",value:()=>1},second],(a,b)=>a()===b()),"comparator");
 check(r.setPluginOverlay("p",[second])&&r.find("one")===undefined,"replace");
 check(r.clearPluginOverlay("p")&&!r.clearPluginOverlay("p")&&r.find("two")===undefined,"clear");
 r.setPluginOverlay("p",[first]);
 r.resetForTesting();
 check(r.find("one")===undefined,"reset");
 check(failure instanceof Dependency&&failure.name==="UpstreamPluginDependencyUnavailableError"&&failure.contributionType==="customModelMetadata"&&failure.contributionId==="example"&&failure.message==="provider offline","native error");
 return true
 }`)
	if err != nil || result != true {
		t.Fatal(result, err)
	}
	_, err = r.run(t.Context(), "inspect", module, `({UpstreamPluginDependencyUnavailableError:E})=>{throw new E("customModelMetadata","one","test")}`)
	if dep, ok := err.(*core.UpstreamPluginDependencyUnavailableError); !ok || dep.ContributionType != "customModelMetadata" || dep.ContributionID != "one" || dep.Message != "test" {
		t.Fatal(err)
	}
}

func TestSharedMetadataRegistry(t *testing.T) {
	r := testRealm(t)
	module, err := ServerImport("@floway-dev/upstream")
	if err != nil {
		t.Fatal(err)
	}
	registry := core.GetUpstreamContributionRegistry[*custom.MetadataRegistration]("customModelMetadata")
	t.Cleanup(registry.ResetForTesting)
	result, err := r.run(t.Context(), "inspect", module, `({getUpstreamContributionRegistry:get})=>{
 const r=get("customModelMetadata"),value={};
 const entries=[{id:"a",value},{id:"b",value}];
 if(!r.setPluginOverlay("plugin",entries))return false;
 const first=r.find("a");
 return first.value===value&&!r.setPluginOverlay("plugin",entries.reverse())&&first===r.find("a")
 }`)
	if err != nil || result != true {
		t.Fatal(result, err)
	}
	if entry, ok := registry.Find("a"); !ok || entry.PluginID != "plugin" {
		t.Fatal(entry, ok)
	}
	custom.ResetMetadataProvidersForTesting()
	result, err = r.run(t.Context(), "inspect", module, `({getUpstreamContributionRegistry:get})=>get("customModelMetadata").find("a")===undefined`)
	if err != nil || result != true {
		t.Fatal(result, err)
	}
}

func TestMetadataOverlayABI(t *testing.T) {
	r := testRealm(t)
	module, err := ServerImport("@floway-dev/upstream")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(custom.ResetMetadataProvidersForTesting)
	u := &shared.UpstreamRecord{ID: "u", Kind: "custom", OptionOverrides: object(), Config: object("apiKey", "", "baseUrl", "https://example.test", "ingressHeadersRules", jsonx.NewArray(), "endpoints", object("openaiChatCompletions", object()), "metadataProviders", jsonx.NewArray("provider"))}
	for _, tc := range []struct {
		name, value string
		fetches     int
		message     string
	}{
		{"owner and storage", `{storage:{kv:1,files:2},enricher:function(entries,c){
   "use strict";
   if(this!==undefined||c.pluginId!=="owner"||c.kv!==1||c.files!==2||!(c.signal instanceof AbortSignal))throw Error("metadata context");
   if(Object.keys(c).join()!=="pluginId,upstreamId,baseUrl,authStyle,kv,files,signal")throw Error(Object.keys(c));
   if(Object.keys(entries[0]).join()!=="model,rawItem")throw Error("metadata entry");
   if(Object.keys(entries[0].model).join()!=="kind,endpoints,upstreamModelId")throw Error("model keys "+Object.keys(entries[0].model));
   return entries.map(({model})=>model)
  }}`, 1, ""},
		{"null", "null", 0, "Cannot read properties of null (reading 'enricher')"},
		{"undefined", "undefined", 0, "Cannot read properties of undefined (reading 'enricher')"},
		{"missing storage", "{enricher:()=>[]}", 1, "Cannot read properties of undefined (reading 'kv')"},
		{"missing callback", "{storage:{}}", 1, "enricher is not a function"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			installed, err := r.run(t.Context(), "inspect", module, `({getUpstreamContributionRegistry:get})=>get("customModelMetadata").setPluginOverlay("owner",[{id:"provider",value:`+tc.value+`}])`)
			if err != nil || installed != true {
				t.Fatal(installed, err)
			}
			calls := 0
			models, err := custom.Registration.GetModels(t.Context(), u, core.ModelsRequest{Fetcher: func(context.Context, string, httpx.FetchInit) (*httpx.Response, error) {
				calls++
				return &httpx.Response{Status: 200, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"m"}]}`))}, nil
			}})
			if calls != tc.fetches {
				t.Errorf("fetch count %d, want %d", calls, tc.fetches)
			}
			if tc.message == "" {
				if err != nil || len(models) != 1 {
					t.Fatal(models, err)
				}
			} else if e, ok := err.(*Exception); !ok || e.Name != "TypeError" || e.Message != tc.message {
				t.Fatal(err)
			}
		})
	}
}
