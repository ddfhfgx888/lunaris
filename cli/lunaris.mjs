import {fileURLToPath} from 'node:url';
import fs from 'node:fs';
import path from 'node:path';
import os from 'node:os';
import {parseArgs, stripVTControlCharacters} from 'node:util';
import {setTimeout as sleep} from 'node:timers/promises';
import {createInterface} from 'node:readline/promises';
import {LocalGateway} from '../windows/desktop/electron/pi/gateway.ts';
import {PiSession} from '../windows/desktop/electron/pi/session.ts';
import {appendPrompt,thinkingFor} from '../windows/desktop/electron/pi/engine.ts';
import {isHighRiskPath} from '../windows/desktop/electron/agent/policy.ts';

const clean = text => stripVTControlCharacters(String(text)).replace(/[\x00-\x08\x0b-\x1f\x7f-\x9f\u202a-\u202e\u2066-\u2069]/g,'');
const help = [
  'Lunaris Code · Pi',
  'npm run code -- --host https://your-site --dir ./project [--model ID] [--ask] [任务]',
  '--setup 引导配置站点和默认模型，只保存在本机，不保存授权令牌。',
  '默认只读计划模式。--ask 允许申请修改，需在交互终端逐次确认。',
  '--models 列出可用模型。--host 也可使用 LUNARIS_HOST，支持 HTTPS 或本机回环 HTTP。',
  '启动后按网页提示授权。可用 LUNARIS_AGENT_TOKEN 注入已有代理令牌。',
  '--thinking none|low|medium|high|max 选择推理强度。--skill 路径 显式加载可信 SKILL.md，可重复。',
  '交互命令  /exit  /new  /models  /model ID'
].join('\n');
const abort = new AbortController();
const signal = abort.signal;
process.once('SIGINT',()=>abort.abort());

const cliHeaders = { 'X-Lunaris-Client': 'Lunaris-CLI/0.1.0', 'X-Lunaris-Platform': 'cli' };

async function auth(origin) {
  let token=process.env.LUNARIS_AGENT_TOKEN;
  delete process.env.LUNARIS_AGENT_TOKEN;
  let refreshToken, refreshing;
  async function post(route,fields) {
    const r=await fetch(origin+'/api/v1/agent/device/'+route,{
      method:'POST',redirect:'error',headers:cliHeaders,body:new URLSearchParams(fields),
      signal:AbortSignal.any([signal,AbortSignal.timeout(15000)])
    });
    const data=await r.json().catch(()=>({}));
    if(!r.ok && !['authorization_pending','slow_down'].includes(data.error)) {
      if (data.code === 'risk.denied') throw Error('平台风控策略限制了本次 CLI 请求：' + (data.message || '请联系管理员'));
      throw Error(data.error_description || data.message || data.error || ('HTTP '+r.status));
    }
    return data;
  }
  function accept(data) {
    if(!data.access_token?.startsWith('lxa-')) throw Error('无效的设备授权结果');
    refreshToken=data.refresh_token;
    return token=data.access_token;
  }
  if(!token) {
    const d=await post('code',{client_name:'Lunaris Code CLI',scope:'v1:chat'});
    if(!d.device_code || !d.user_code) throw Error('未取得设备码');
    console.error(`请在浏览器打开以下链接登录并授权：\n  ${origin}/app/device?user_code=${encodeURIComponent(d.user_code)}\n设备码：${clean(d.user_code)}`);
    const until=Date.now()+(Number(d.expires_in)||300)*1000;
    let seconds=Math.max(1, Number(d.interval)||5);
    while(Date.now()<until){
      await sleep(seconds*1000,undefined,{signal});
      const data=await post('token',{grant_type:'urn:ietf:params:oauth:grant-type:device_code',device_code:d.device_code});
      if(data.error==='slow_down'){seconds+=5;continue}
      if(data.error==='authorization_pending')continue;
      accept(data);
      break;
    }
  }
  if(!token?.startsWith('lxa-'))throw Error('请重新授权或使用有效的 Lunaris 代理令牌');
  return {
    get:async()=>token,
    refresh:async()=>{
      if(!refreshToken)throw Error('代理令牌已过期，请重新授权');
      return refreshing??=post('token',{grant_type:'refresh_token',refresh_token:refreshToken}).then(accept).finally(()=>{refreshing=undefined});
    },
    revoke:async()=>{
      if(!refreshToken)return;
      try{await fetch(origin+'/api/v1/agent/device/revoke',{method:'POST',body:new URLSearchParams({token:refreshToken}),signal:AbortSignal.timeout(3000)});}catch{}
    }
  };
}

async function main(){
  const {values:o,positionals}=parseArgs({allowPositionals:true,options:{
    thinking:{type:'string'},skill:{type:'string',multiple:true},setup:{type:'boolean'},host:{type:'string'},dir:{type:'string'},model:{type:'string'},models:{type:'boolean'},ask:{type:'boolean'},help:{type:'boolean',short:'h'}
  }});
  if(o.help){console.log(help);return}
  const configPath=path.join(os.homedir(),'.lunaris','code.json');
  const config=fs.existsSync(configPath)&&!o.setup?JSON.parse(fs.readFileSync(configPath,'utf8')):{};
  if(o.setup&&!process.stdin.isTTY)throw Error('--setup 需要交互终端');
  const explicit=o.host||process.env.LUNARIS_HOST;
  if(process.env.LUNARIS_AGENT_TOKEN&&!explicit)throw Error('使用环境令牌请明确指定 --host 或 LUNARIS_HOST');
  const prompt=async message=>{
    const rl=createInterface({input:process.stdin,output:process.stderr});
    rl.on('SIGINT',()=>abort.abort());
    try{return (await rl.question(message,{signal})).trim()}finally{rl.close()}
  };
  const site=explicit||(o.setup?await prompt('Lunaris 站点地址 › '):config.host);
  if(!site)throw Error(help);
  const host=new URL(site);
  const local=['localhost','127.0.0.1','[::1]'].includes(host.hostname);
  if(host.username||host.password||host.pathname!=='/'||host.search||host.hash||
    !(host.protocol==='https:'||local&&host.protocol==='http:'))throw Error('请输入 HTTPS 站点根地址或本机回环 HTTP 地址');
  const cwd=fs.realpathSync(o.dir||process.env.INIT_CWD||process.cwd());
  if(!o.models&&!o.setup&&(!fs.statSync(cwd).isDirectory()||isHighRiskPath(cwd)||cwd===path.parse(cwd).root))throw Error('请选择普通项目目录');
  if(o.ask&&!process.stdin.isTTY)throw Error('--ask 需要交互终端');
  const thinking=thinkingFor(o.thinking);
  if(o.thinking!==undefined&&!thinking)throw Error('无效的 --thinking');
  const skills=(o.skill??[]).map(name=>{
    const file=fs.realpathSync(path.resolve(cwd,name));
    const stat=fs.statSync(file);
    if(!stat.isFile()||path.basename(file)!=='SKILL.md'||stat.size>16384)throw Error('请选择不超过 16 KiB 的 SKILL.md 文件');
    console.error('载入技能',clean(file));
    return clean(fs.readFileSync(file,'utf8'));
  }).join('\n');
  if(skills.length>16384)throw Error('技能内容合计超长');
  const task=positionals.join(' ').trim();
  if(!task&&!o.models&&!process.stdin.isTTY)throw Error('非交互模式请提供任务');
  const packaged=fs.existsSync(path.join(import.meta.dirname,'launch.mjs'));
  const agent=packaged?import.meta.dirname:path.resolve(import.meta.dirname,'../windows/desktop/agent');
  const runtime={exec:process.execPath,execIsElectron:false,launcher:path.join(agent,'launch.mjs'),
    cli:packaged?path.join(path.dirname(fileURLToPath(import.meta.resolve('@earendil-works/pi-coding-agent'))),'bundle/cli.js'):path.join(agent,'node_modules/@earendil-works/pi-coding-agent/dist/bundle/cli.js'),
    guard:packaged?path.join(agent,"lunaris-guard.ts"):path.resolve(import.meta.dirname,'../infra/sandbox/pi/lunaris-guard.ts')};
  if(!o.models && !o.setup && !fs.existsSync(runtime.cli))throw Error('请先运行 npm ci --prefix windows/desktop/agent --ignore-scripts');
  const tokens=await auth(host.origin);
  const gateway=new LocalGateway({
    origin:()=>host.origin,
    fetch:(url,opts)=>fetch(url,{...opts,headers:{...cliHeaders,...(opts?.headers||{})},redirect:'error'})
  },tokens);
  const temp=fs.mkdtempSync(path.join(os.tmpdir(),'lunaris-code-'));
  let session,rl;
  try{
    await gateway.start();
    const {baseUrl,key}=gateway.register('code');
    const res=await fetch(baseUrl+'/models',{headers:{Authorization:'Bearer '+key},signal:AbortSignal.any([signal,AbortSignal.timeout(20000)])});
    if(!res.ok)throw Error('获取模型失败 HTTP '+res.status);
    const body=await res.json().catch(()=>({}));
    const models=(Array.isArray(body?.data)?body.data:[]).map(m=>m.id).filter(id=>typeof id==='string'&&id&&clean(id)===id&&!id.startsWith('-')&&!id.includes('\n'));
    if(o.models){console.log(models.join('\n'));return}
    if(o.setup){
      if(!models.length)throw Error('此账号暂无可用模型');
      console.error(models.map((m,i)=>(i+1)+'. '+m).join('\n'));
      const index=Number(await prompt('默认模型序号 [1] › ')||'1')-1;
      if(!Number.isInteger(index)||!models[index])throw Error('模型序号无效');
      if(fs.existsSync(configPath)&&await prompt('覆盖原站点和模型？输入 yes 确认 › ')!=='yes')return;
      fs.mkdirSync(path.dirname(configPath),{recursive:true,mode:0o700});
      const tmp=configPath+'.'+process.pid;
      fs.writeFileSync(tmp,JSON.stringify({host:host.origin,model:models[index]},null,2),{mode:0o600,flag:'wx'});
      fs.renameSync(tmp,configPath);
      console.log('已保存',host.origin,models[index]);return;
    }
    let id=o.model||(host.origin===config.host?config.model:null)||models[0];
    if(!models.includes(id))throw Error('没有可用的指定模型，请先运行 --models');
    const permission=o.ask?'ask':'plan';
    let rev=0;
    if(process.stdin.isTTY){
      rl=createInterface({input:process.stdin,output:process.stderr});
      rl.on('SIGINT',()=>abort.abort());
    }
    console.error(clean(cwd),id,permission);
    const question=async label=>(await rl.question(label,{signal})).trim();
    while(!signal.aborted){
      const line=task||await question('Lunaris › ');
      if(!line)continue;
      if(!task&&line==='/exit')break;
      if(!task&&line==='/models'){console.log(models.join('\n'));continue}
      if(!task&&(line==='/new'||line.startsWith('/model '))){
        if(line!=='/new'){
          const next=line.slice(7).trim();
          if(!models.includes(next)){console.error('模型不可用');continue}
          id=next;
        }
        await session?.dispose();session=undefined;rev++;console.error(id);continue;
      }
      const model={id,name:id,reasoning:!!thinking&&thinking!=="off"};
      session??=new PiSession({chatId:'code',cwd,model,permission,runtime,gatewayBase:baseUrl,gatewayKey:key,
        agentDir:path.join(temp,'config'),sessionDir:path.join(temp,String(rev)),thinking,appendPrompt:[appendPrompt(model,cwd,permission),skills].filter(Boolean).join("\n")});
      const result=await session.runTurn(line,{signal,
        emit:(event,data)=>{if(event==='delta.text')process.stdout.write(clean(data.text));if(event==='tool.call')console.error('\n›',clean(data.label))},
        onConfirm:async request=>permission==='ask'&&await question('\n'+clean(request.label)+' '+clean(JSON.stringify(request.args))+'\n允许这次操作？输入 yes 确认 › ')==='yes'
      });
      console.log();
      if(result.status!=='done')throw Error(result.error||'任务停止');
      if(task)break;
    }
  }finally{
    rl?.close();
    await session?.dispose().catch(()=>{});
    await gateway.stop();
    await tokens.revoke?.().catch(()=>{});
    fs.rmSync(temp,{recursive:true,force:true});
  }
}
main().catch(e=>{console.error(signal.aborted?'已停止':clean(e.message));process.exitCode=signal.aborted?130:1});
