package host

const userTimingSource = `
const markTimes=new Map();
function timingError(code,message){return Object.assign(new TypeError(message),{code})}
function timingArgument(args,key="name"){
 if(!args.length)throw timingError("ERR_MISSING_ARGS",'The "'+key+'" argument must be specified')
}
function timestamp(value){
 if(typeof value!=="number")throw nodeArgument("startTime","of type number",value);
 if(value<0)throw timingError("ERR_PERFORMANCE_INVALID_TIMESTAMP",value+" is not a valid timestamp");
 return value
}
function validateMarkName(name){
 if(["nodeStart","v8Start","environment","loopStart","loopExit","bootstrapComplete"].includes(name))
  throw timingError("ERR_INVALID_ARG_VALUE","The argument 'name' is invalid. Received '"+name+"'");
}
function markTime(value){
 if(typeof value==="number")return timestamp(value);
 const name=""+value;
 if(!markTimes.has(name))throw new DOMException('The "'+name+'" performance mark has not been set',"SyntaxError");
 return markTimes.get(name)
}
class PerformanceEntry{
 #name;#type;#start;#duration;
 constructor(token=undefined,name,type,start,duration){
  checkConstructor(token);
  this.#name=name;this.#type=type;this.#start=start;this.#duration=duration
 }
 get name(){return this.#name}
 get entryType(){return this.#type}
 get startTime(){return this.#start}
 get duration(){return this.#duration}
 toJSON(){return {name:this.name,entryType:this.entryType,startTime:this.startTime,duration:this.duration}}
}
class PerformanceMark extends PerformanceEntry{
 #detail;
 constructor(name,options=undefined){
  timingArgument(arguments);
  name=""+name;
  validateMarkName(name);
  if(options!=null&&(typeof options!=="object"||Array.isArray(options)))throw nodeArgument("options","of type object",options);
  const start=timestamp(options?.startTime??go.now());
  super(hostToken,name,"mark",start,0);
  markTimes.set(name,start);
  this.#detail=structuredClone(options?.detail??null)
 }
 get detail(){return this.#detail}
 toJSON(){return {...super.toJSON(),detail:this.#detail}}
}
class PerformanceMeasure extends PerformanceEntry{
 #detail;
 constructor(token=undefined,name,start,duration,detail){
  super(token,name,"measure",start,duration);
  this.#detail=structuredClone(detail??null)
 }
 get detail(){return this.#detail}
 toJSON(){return {...super.toJSON(),detail:this.#detail}}
}
function checkPerformance(receiver){
 if(receiver!==performance)throw timingError("ERR_INVALID_THIS",'Value of "this" must be of type Performance')
}
class Performance extends EventTarget{
 #origin;#entries=[];
 constructor(token=undefined){super();checkConstructor(token);this.#origin=Date.now()-go.now()}
 get timeOrigin(){checkPerformance(this);return this.#origin}
 toJSON(){checkPerformance(this);return {timeOrigin:this.#origin}}
 now(){checkPerformance(this);return go.now()}
 mark(name,options=undefined){
  checkPerformance(this);
  timingArgument(arguments);
  const m=new PerformanceMark(name,options);
  this.#entries.push(m);return m
 }
 measure(name,options=undefined,endMark=undefined){
  checkPerformance(this);
  timingArgument(arguments);
  if(typeof name!=="string")throw nodeArgument("name","of type string",name);
  const named=typeof options==="string";
  const {start,end,duration,detail}=named?{start:options}:options??{};
  if(!named&&(start!==undefined||end!==undefined)&&(endMark!==undefined||start!==undefined&&end!==undefined&&duration!==undefined))
   throw timingError("ERR_PERFORMANCE_MEASURE_INVALID_OPTIONS","Invalid performance measure options");
  let begin;
  const finish=endMark!==undefined?markTime(endMark):end!==undefined?markTime(end):
   start!==undefined&&duration!==undefined?(begin=markTime(start))+markTime(duration):go.now();
  begin??=start!==undefined?markTime(start):end!==undefined&&duration!==undefined?finish-markTime(duration):0;
  const m=new PerformanceMeasure(hostToken,name,begin,finish-begin,detail);
  this.#entries.push(m);return m
 }
 getEntries(){checkPerformance(this);return this.#entries.slice().sort((a,b)=>a.startTime-b.startTime||(a.entryType==="measure")-(b.entryType==="measure"))}
 getEntriesByType(type){checkPerformance(this);timingArgument(arguments,"type");type=""+type;return this.getEntries().filter(e=>e.entryType===type)}
 getEntriesByName(name,type=undefined){
  checkPerformance(this);
  timingArgument(arguments);name=""+name;
  return (type===undefined?this.getEntries():this.getEntriesByType(type)).filter(e=>e.name===name)
 }
 #clear(type,name){this.#entries=this.#entries.filter(e=>e.entryType!==type||name!==undefined&&e.name!==name)}
 clearMarks(name=undefined){
  checkPerformance(this);
  if(name===undefined)markTimes.clear();
  else{name=""+name;validateMarkName(name);markTimes.delete(name)}
  this.#clear("mark",name)
 }
 clearMeasures(name=undefined){checkPerformance(this);this.#clear("measure",name===undefined?name:""+name)}
 clearResourceTimings(name=undefined){checkPerformance(this);this.#clear("resource",name===undefined?name:""+name)}
}
const performance=new Performance(hostToken);
const timingClasses={Performance,PerformanceEntry,PerformanceMark,PerformanceMeasure};
for(const ctor of Object.values(timingClasses))webClass(ctor);
webGlobals(timingClasses);
`
