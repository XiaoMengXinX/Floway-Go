package host

const schemaJSONSource = `
const emailPattern=/^(?:[A-Za-z0-9_'+\-]+\.)*[A-Za-z0-9_'+\-]*[A-Za-z0-9_+-]@(?:[A-Za-z0-9][A-Za-z0-9\-]*\.)+[A-Za-z]{2,}$/;
function describeSchema(schema,description){
 Object.defineProperty(schema,"description",{value:description,configurable:true});
 return schema
}
function documentSchema(s){
 if(s instanceof ZodObject){
  const properties={},required=[];
  for(const [name,field] of Object.entries(s.shape)){
   properties[name]=documentSchema(field);
   if(!field.optionalInput)required.push(name)
  }
  return {type:"object",properties,...required.length?{required}:{},...s.mode==="loose"?{}:{additionalProperties:false}}
 }
 if(s.jsonSchema)return {...s.jsonSchema};
 if(s.inner)return documentSchema(s.inner);
 return {}
}
function toJSONSchema(s,options){
 const doc=documentSchema(s);
 if(s.description)doc.description=s.description;
 return {$schema:"https://json-schema.org/draft/2020-12/schema",...doc}
}
function fromJSONSchema(doc,options){
 if(doc.anyOf)return z.union(doc.anyOf.map(d=>fromJSONSchema(d,options)));
 if(doc.enum)return z.enum(doc.enum);
 if("const" in doc)return z.literal(doc.const);
 let schema;
 switch(doc.type){
 case "object":{
  const shape={};
  for(const [k,v] of Object.entries(doc.properties??{})){
   const prop=fromJSONSchema(v,options);
   shape[k]=doc.required?.includes(k)?prop:prop.optional()
  }
  schema=doc.additionalProperties===false?z.strictObject(shape):z.object(shape);break
 }
 case "array":schema=z.array(fromJSONSchema(doc.items??{},options));break;
 case "boolean":schema=z.boolean();break;
 case "number":schema=z.number();break;
 case "integer":schema=z.int();break;
 case "null":schema=z.null();break;
 case "string":schema=z.string();if(doc.format==="email")schema=schema.email();else if(doc.pattern)schema=schema.regex(new RegExp(doc.pattern));break;
 default:schema=z.unknown()
 }
 for(const [bound,method] of [["minimum","min"],["maximum","max"],["minLength","min"],["maxLength","max"],["minItems","min"],["maxItems","max"]]){
  if(doc[bound]!==undefined)schema=schema[method](doc[bound])
 }
 if(doc.description)schema.describe(doc.description);
 return schema
}
function prettifyError(error,options={}){
 return [...error.issues].sort((a,b)=>a.path.length-b.path.length).map(i=>{
  const path=i.path.map((k,n)=>typeof k==="number"?"["+k+"]":/^[a-zA-Z_$][a-zA-Z0-9_$]*$/.test(k)?(n?".":"")+k:"["+JSON.stringify(k)+"]").join("");
  return "✖ "+i.message+(path?"\n  → at "+path:"")
 }).join("\n")
}
function flattenError(error,mapper=i=>i.message){
 const formErrors=[],fieldErrors={};
 for(const i of error.issues){if(!i.path.length)formErrors.push(mapper(i));else (fieldErrors[i.path[0]]??=[]).push(mapper(i))}
 return {formErrors,fieldErrors}
}
function treeifyError(error,mapper=i=>i.message){
 const root={errors:[]};
 function add(i,path){
  if(i.code==="invalid_union"&&i.errors?.length){
   for(const list of i.errors)for(const nested of list)add(nested,[...path,...nested.path]);
   return
  }
  let o=root;
  for(const k of path){
   const children=typeof k==="number"?(o.items??=[]):(o.properties??={});
   o=children[k]??={errors:[]}
  }
  o.errors.push(mapper(i))
 }
 for(const i of error.issues)add(i,i.path);
 return root
}
function formatError(error,mapper=i=>i.message){
 const convert=node=>Object.assign({_errors:node.errors},Object.fromEntries(Object.entries(node.properties??node.items??{}).map(([k,v])=>[k,convert(v)])));
 return convert(treeifyError(error,mapper))
}
function registry(){
 let data=new WeakMap();const ids=new Map();
 return {add(s,m){if(m?.id)ids.set(m.id,s);data.set(s,m);return this},remove(s){const id=data.get(s)?.id;if(id)ids.delete(id);data.delete(s);return this},has:s=>data.has(s),get:s=>data.get(s),clear(){ids.clear();data=new WeakMap()}}
}
const globalRegistry=registry();
function memoizer(){
 let done=false,value;
 return fn=>{if(!done){value=fn();done=true}return value}
}
Object.assign(z,{prettifyError,formatError,flattenError,treeifyError,toJSONSchema,fromJSONSchema,
 registry,globalRegistry,memoizer,locales:{en:()=>({localeError:i=>i.message??"Invalid input"})},
 regexes:{email:emailPattern},$brand:Symbol("zod_brand"),$input:Symbol("zod_input"),$output:Symbol("zod_output"),
 NEVER:Object.freeze({status:"aborted"}),INVALID:Symbol("INVALID")});
`
