var e=(e,t)=>e.error?e:{data:t(e.data)},t=(e,t)=>{let n={...e},r={},i=null;for(let e of Object.keys(t)){let a=t[e];a.error?(r[e]=a.error.message,i??=a.error.message):(n[e]=a.data,r[e]=null)}return{values:n,errors:r,error:i}};export{t as n,e as t};
//# debugId=088fe11a-9448-4dc2-ad8f-45b08ba65b94
//# sourceMappingURL=partial-results-Ij-EalEi.js.map