import { readFileSync } from "node:fs";

let source = readFileSync(process.argv[2], "utf8");
function replace(before, after, count = 1) {
  const parts = source.split(before);
  if (parts.length !== count + 1) throw Error("Unexpected urlpattern-polyfill source: " + before);
  source = parts.join(after);
}

replace('case"wws"', 'case"wss"');
replace("s[c]=h", "Object.defineProperty(s,c,{value:h,enumerable:true,configurable:true,writable:true})");

replace("if(o)throw new TypeError", "if(o!==undefined)throw new TypeError");
replace("throw new TypeError(`Failed to construct 'URLPattern': ${o.message}`)",
        'throw Object.assign(new TypeError("Failed to construct URLPattern"),{code:"ERR_INVALID_URL_PATTERN"})');

// String inputs have already passed through the URL parser. applyInit is for dictionaries.
replace('r.search!==""?r.search.substring(1,r.search.length):void 0', 'r.search.substring(1)');
replace('r.hash!==""?r.hash.substring(1,r.hash.length):void 0', 'r.hash.substring(1)');
replace("n=L(n,xe(t,r),!1)", "n=xe(t,r)", 2);

// A dictionary pathname is a component. Use the pathname setter so that
// "?", "#" and leading "//" stay in the path.
replace('let n=e[0]=="/";return e=new URL(n?e:"/-"+e,"https://example.com").pathname,n||(e=e.substring(2,e.length)),e', 'return pe(e)');

// Keep the last successful compilation of each component. The encoder distinguishes
// opaque from hierarchical paths and IPv6 from ordinary hostnames.
replace("var M=class", "const compiled=Object.create(null);var M=class");
replace("switch(this.#t[s]=[],s)", "switch(s)");
replace("this.#s[s]=_(c,i),this.#n[s]=z(this.#s[s],this.#t[s],i),this.#e[s]=Ne(this.#s[s],i),this.#l=this.#l||this.#s[s].some(h=>h.type===2)", `
  let entry=compiled[s];
  if(!entry||entry.value!==c||entry.encoder!==i.encodePart||entry.ignoreCase!==i.ignoreCase){
    const names=[],parts=_(c,i),regexp=z(parts,names,i),pattern=Ne(parts,i);
    entry=compiled[s]={value:c,encoder:i.encodePart,ignoreCase:i.ignoreCase,names,parts,regexp,pattern,groups:parts.some(h=>h.type===2)};
  }
  this.#s[s]=entry.parts;
  this.#t[s]=entry.names;
  this.#n[s]=new RegExp(entry.regexp);
  this.#e[s]=entry.pattern;
  this.#l ||= entry.groups;
`);
process.stdout.write(source);
