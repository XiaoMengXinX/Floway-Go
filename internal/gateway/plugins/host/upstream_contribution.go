package host

const upstreamContributionSource = `
class UpstreamPluginDependencyUnavailableError extends Error{
 constructor(contributionType,contributionId,message){
  super(message??('Plugin contribution "'+contributionId+'" ('+contributionType+') is not loaded (its owning plugin may be disabled or unavailable).'));
  this.contributionType=contributionType;
  this.contributionId=contributionId;
  this.name="UpstreamPluginDependencyUnavailableError"
 }
}
const upstreamContributionRegistries=new Map();
function getUpstreamContributionRegistry(namespace){
 if(!namespace.trim())throw new Error("Upstream contribution registry namespace must be a non-empty string.");
 if(upstreamContributionRegistries.has(namespace))return upstreamContributionRegistries.get(namespace);
 const native=namespace==="customModelMetadata"?go.metadataRegistry:null;
 const overlays=new Map(),byId=new Map();
 const find=native?native.find:id=>byId.get(id);
 function clearPluginOverlay(pluginId){
  if(native)return native.clear(pluginId);
  const entries=overlays.get(pluginId);
  if(!entries)return false;
  for(const id of entries.keys())byId.delete(id);
  return overlays.delete(pluginId)
 }
 const registry={
  find,
  setPluginOverlay(pluginId,entries,sameValue=Object.is){
   if(!entries.length)return clearPluginOverlay(pluginId);
   const next=new Map();
   for(const {id,value} of entries){
    if(next.has(id))throw new Error('Plugin "'+pluginId+'" registers duplicate "'+namespace+'" contribution "'+id+'".');
    const owner=find(id);
    if(owner&&owner.pluginId!==pluginId)throw new Error('"'+namespace+'" contribution "'+id+'" conflicts with plugin "'+owner.pluginId+'".');
    next.set(id,{pluginId,id,value})
   }
   const size=native?native.count(pluginId):overlays.get(pluginId)?.size;
   if(size===next.size&&entries.every(({id,value})=>{
    const old=find(id);
    return old&&sameValue(old.value,value)
   }))return false;
   if(native)return native.set(pluginId,Array.from(next.values(),entry=>[entry.id,new StageRef(entry)]));
   clearPluginOverlay(pluginId);
   overlays.set(pluginId,next);
   for(const [id,entry] of next)byId.set(id,entry);
   return true
  },
  clearPluginOverlay,
  resetForTesting(){if(native)return native.reset();overlays.clear();byId.clear()}
 };
 upstreamContributionRegistries.set(namespace,registry);
 return registry
}
`
