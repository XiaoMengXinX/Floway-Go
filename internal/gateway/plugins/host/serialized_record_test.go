package host

import (
	"testing"

	"github.com/XiaoMengXinX/Floway-Go/internal/jsonx"
	"github.com/XiaoMengXinX/Floway-Go/internal/upstreams/core/shared"
)

func TestExportIsolatedRealms(t *testing.T) {
	ctx := t.Context()
	registration := func() *Reference {
		t.Helper()
		ref, err := testRealm(t).run(ctx, "evaluate", `({
			runtime:{},encoded:0,
			serializeFull(base,u){
				if(u.id==="bad")throw Error("broken serializer");
				return {toJSON:key=>{
					if(u.id.startsWith("fail-"))throw Error(u.id);
					Promise.resolve().then(()=>this.encoded++);
					return [key,base.id,this.encoded]
				}}
			}
		})`)
		if err != nil {
			t.Fatal(err)
		}
		return ref.(*Reference)
	}
	a, b := registration(), registration()
	row := func(reg *Reference, id string) *exportCall {
		return &exportCall{reg: reg, record: record(&shared.UpstreamRecord{ID: id})}
	}
	serialize := func(second, third string) ([]jsonx.Value, error) {
		rows := []jsonx.Value{row(a, "a"), row(b, second), row(a, third)}
		var batch ExportBatch
		if err := batch.AddKind(ctx, rows, []int{0, 2}); err != nil {
			return nil, err
		}
		if err := batch.AddKind(ctx, rows, []int{1}); err != nil {
			return nil, err
		}
		return rows, batch.Encode(ctx, rows)
	}
	if _, err := serialize("bad", "c"); err == nil || err.Error() != "broken serializer" {
		t.Fatalf("serializer error = %v", err)
	}
	rows, err := serialize("b", "c")
	if err != nil {
		t.Fatal(err)
	}
	got, err := jsonx.Encode(jsonx.NewArray(rows...))
	const want = `[["0","a",0],["1","b",0],["2","c",0]]`
	if err != nil || string(got) != want {
		t.Fatalf("export = %s, err = %v, want %s", got, err, want)
	}
	if _, err := serialize("fail-b", "fail-c"); err == nil || err.Error() != "fail-b" {
		t.Fatalf("toJSON error = %v, want fail-b", err)
	}
}
