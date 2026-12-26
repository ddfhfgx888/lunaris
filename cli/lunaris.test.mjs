import {test} from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import os from 'node:os';
import fs from 'node:fs';
import path from 'node:path';
const run=async(...args)=>{
 const env={...process.env};
 delete env.LUNARIS_AGENT_TOKEN;
 return promisify(execFile)(process.execPath,['--experimental-transform-types',process.env.LUNARIS_TEST_CLI||path.join(import.meta.dirname,'lunaris.mjs'),...args],{env,timeout:35000});
};
test('reject a nonlocal HTTP site and noninteractive edits',async()=>{
 await assert.rejects(run('--host','http://example.org','--models'),/HTTPS/);
 await assert.rejects(run('--host','http://127.0.0.1','--ask','test'),/交互终端/);
});
test('device authorization, model listing and Pi read-only turn',async t=>{
 const hasPi=fs.existsSync(path.resolve(import.meta.dirname,'../windows/desktop/agent/node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js'));
 let chats=0;
 const server=http.createServer(async(req,res)=>{
  let raw='';
  for await(const chunk of req)raw+=chunk;
  const json=obj=>{res.setHeader('content-type','application/json');res.end(JSON.stringify(obj))};
  if(req.url==='/api/v1/agent/device/code')return json({user_code:'DEMO',device_code:'mock',expires_in:60,interval:1});
  if(req.url==='/api/v1/agent/device/token'&&new URLSearchParams(raw).get('device_code')==='mock')return json({access_token:'lxa-mock'});
  if(req.headers.authorization!=='Bearer lxa-mock'){res.writeHead(401);res.end();return}
  if(req.url==='/v1/models')return json({data:[{id:'preview-mini'}]});
  if(req.url!=='/v1/chat/completions'){res.writeHead(404);res.end();return}
  const body=JSON.parse(raw);
  assert.match(JSON.stringify(body.messages),/LunarisSkillFixture/);
  assert.equal(body.model,'preview-mini');
  assert.ok(!body.tools?.some(tool=>['bash','powershell','write','edit'].includes(tool.function.name)));
  chats++;
  res.writeHead(200,{'content-type':'text/event-stream'});
  for(const [delta,finish_reason] of [[{role:'assistant',content:'Lunaris test OK'},null],[{},'stop']]){
    res.write('data: '+JSON.stringify({id:'c1',object:'chat.completion.chunk',model:body.model,created:1,choices:[{index:0,delta,finish_reason}]})+'\n\n');
  }
  res.end('data: [DONE]\n\n');
 });
 await new Promise(resolve=>server.listen(0,'127.0.0.1',resolve));
 t.after(()=>server.close());
 const host='http://127.0.0.1:'+server.address().port;
 const result=await run('--host',host,'--models');
 assert.match(result.stdout,/preview-mini/);
 if(!hasPi){t.diagnostic('Install windows/desktop/agent to exercise Pi');return}
 const dir=fs.mkdtempSync(path.join(os.tmpdir(),'lunaris-fixture-'));
 t.after(()=>fs.rmSync(dir,{recursive:true,force:true}));
 const skill=path.join(dir,'SKILL.md');
 fs.writeFileSync(skill,'LunarisSkillFixture');
 const {stdout}=await run('--host',host,'--dir',import.meta.dirname,'--model','preview-mini','--skill',skill,'--thinking','medium','test');
 assert.match(stdout,/Lunaris test OK/);
 assert.equal(chats,1);
});
