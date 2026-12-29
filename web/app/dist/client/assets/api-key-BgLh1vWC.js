var e=[`generate`,`custom`],t=new Intl.Collator(`en`,{numeric:!0}),n=(e,t)=>e<t?-1:+(e>t),r=(e,r)=>t.compare(e,r)||n(e,r),i=(e,t)=>r(e.name,t.name)||n(e.id,t.id),a=e=>e.toSorted(i),o=(e,t)=>e.toSorted((e,n)=>i({id:e,name:t.get(e)??e},{id:n,name:t.get(n)??n}));export{a as i,i as n,o as r,e as t};
//# debugId=602e1d6f-582c-4cb0-ae1e-5b9d65f9697a
//# sourceMappingURL=api-key-BgLh1vWC.js.map