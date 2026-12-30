package host

import "testing"

func TestRawJSONFromToJSON(t *testing.T) {
	r := testRealm(t)
	const source = `({value:{toJSON(){return JSON.rawJSON("9007199254740993")}}})`
	box, err := r.run(t.Context(), "evaluate", source)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("encodeRecord", func(t *testing.T) {
		got, err := r.run(t.Context(), "encodeRecord", box, "0", nil)
		if err != nil || got != "9007199254740993" {
			t.Fatalf("encodeRecord = %v, %v", got, err)
		}
	})
	t.Run("stringify", func(t *testing.T) {
		got, err := r.run(t.Context(), "inspect", box, `({value}) => {
			const raw=JSON.rawJSON("-0");
			const item={toJSON(){return JSON.rawJSON('"\\u0061"')}};
			const text=JSON.stringify([value,raw,item,{rawJSON:"1"}]);
			const replaced=JSON.stringify({item},function(k,v){
				return this.item===item && k==="item" && JSON.isRawJSON(v) ? raw : v
			});
			try{String(raw)}catch(e){return text+"|"+replaced+"|"+String(e)}
		}`)
		const want = `[9007199254740993,-0,"\u0061",{"rawJSON":"1"}]|{"item":-0}|TypeError: Cannot convert object to primitive value`
		if err != nil || got != want {
			t.Fatalf("JSON.stringify = %v, %v, want %s", got, err, want)
		}
	})
}
