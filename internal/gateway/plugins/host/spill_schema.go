package host

// JS consumers observe both field order and shared subtrees across exports.
const spillSchemaSource = `
{
 const fields=fields=>({fields}),items=items=>({items}),textItems=items=>({text:true,items});
 const text=()=>fields({text:true});
 const source=fields({
  data:true,url:true,content:textItems(fields({text:true,source:fields({data:true,url:true})}))
 });
 modules["@floway-dev/protocols/anthropic-messages"].ANTHROPIC_MESSAGES_PAYLOAD_SPILL_SCHEMA=fields({
  system:textItems(text()),
  messages:items(fields({content:textItems(fields({
   text:true,thinking:true,source,
   content:textItems(fields({text:true,source,content:items(text())}))
  }))}))
 });
 const inlineData=()=>fields({data:true});
 const content=fields({parts:items(fields({
  text:true,inlineData:inlineData(),fileData:fields({fileUri:true}),
  functionResponse:fields({parts:items(fields({inlineData:inlineData()}))})
 }))});
 const generate=fields({contents:items(content),systemInstruction:content});
 Object.assign(modules["@floway-dev/protocols/gemini-generate-content"],{
  GEMINI_COUNT_TOKENS_PAYLOAD_SPILL_SCHEMA:fields({contents:items(content),generateContentRequest:generate}),
  GEMINI_GENERATE_CONTENT_PAYLOAD_SPILL_SCHEMA:generate
 });
 modules["@floway-dev/protocols/openai-chat-completions"].OPENAI_CHAT_COMPLETIONS_PAYLOAD_SPILL_SCHEMA=fields({
  prediction:fields({content:textItems(text())}),
  messages:items(fields({
   content:textItems(fields({
    text:true,refusal:true,image_url:fields({url:true}),input_audio:fields({data:true}),file:fields({file_data:true})
   })),
   refusal:true,reasoning:true,reasoning_text:true,reasoning_content:true,
   tool_calls:items(fields({custom:fields({input:true})}))
  }))
 });
 modules["@floway-dev/protocols/openai-images"].OPENAI_IMAGES_EDITS_PAYLOAD_SPILL_SCHEMA=fields({
  images:items(fields({image_url:true})),mask:fields({image_url:true})
 });
 const part={text:true,refusal:true,image_url:true,file_data:true,file_url:true,audio_url:true};
 const tool=fields({input_image_mask:fields({image_url:true})});
 const item=fields({
  content:textItems(fields(part)),
  output:{text:true,fields:{image_url:true},items:fields({...part,stdout:true,stderr:true})},
  input:true,summary:items(text()),results:items(text()),tools:items(tool),
  code:true,result:true,revised_prompt:true,outputs:items(fields({logs:true,url:true})),
  operation:fields({diff:true}),error:true
 });
 Object.assign(modules["@floway-dev/protocols/openai-responses"],{
  OPENAI_RESPONSES_ITEM_SPILL_SCHEMA:item,
  OPENAI_RESPONSES_PAYLOAD_SPILL_SCHEMA:fields({instructions:true,input:textItems(item),tools:items(tool)})
 })
}
`
