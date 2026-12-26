import { UpdatePanel } from './AdminOps';
import { useState } from 'react';
import { tr } from '../i18n';
import { api } from '../lib/api';
import { CheckRow, Field, FieldGrid, Loaded, NumberInput, TextInput, TextArea, runAction, SaveRow, Section, useData, useDraft } from './AdminUi';

type Benefit={discount:number;until:number;chatRpm:number;paymentBlocked:boolean;chatBlocked:boolean};
type Policy = { benefits:Record<string,Benefit>|null;maxOrder:number;maxDaily:number;paymentAge:number;requireVerified:boolean;requireVerifiedChat:boolean;loginNotices:boolean;blockedMethods:string;timeOffset:number; enabled:boolean; observe:boolean; notices:boolean; grants:Record<string,string[]>|null; languages:string; platforms:string; blocked:string; words:string; start:number; end:number; chat:number; payment:number; register:number; login:number };
const permissions = { review:tr('账号审核'), finance:tr('财报'), support:tr('客服概览'), updates:tr('安装服务端更新'), stats:tr('统计'), system:tr('系统状态'), audit:tr('审计日志'), users:tr('用户列表'), usage:tr('用量排行') };
const url='/platform/protection';

export function AdminProtection(){
  const state=useData<Policy>(url);
  return <Loaded state={state}>{p=><Editor initial={p} reload={state.reload}/>}</Loaded>;
}

function Editor({initial,reload}:{initial:Policy; reload:()=>void}){
  const d=useDraft(initial);
  const f=d.v!;
  const [saving,setSaving]=useState(false);
  const benefits=f.benefits??{};
  const [names,setNames]=useState<Record<string,string>>({});
  const [part,show]=useState('risk');
  const namesById=(id:string)=>names[id]||id;
  const change=(id:string,patch:Partial<Benefit>)=>d.set({benefits:{...benefits,[id]:{...benefits[id],...patch}}});
  const grants=f.grants ?? {};
  return <form className="grid gap-5" onSubmit={async e=>{
    e.preventDefault();
    setSaving(true);
    try{if(await runAction(()=>api(url,'PUT',f),tr('已保存')))reload();}finally{setSaving(false)}
  }}>
    <nav className="flex flex-wrap gap-x-5 gap-y-2 items-center">
      {Object.entries({risk:tr('访问风控'),orders:tr('下单规则'),people:tr('个人策略'),staff:tr('运营人员权限'),mail:tr('账户通知')}).map(([k,label])=><button type="button" key={k} aria-pressed={part===k} onClick={()=>show(k)} className={'text-sm py-1 hover:underline underline-offset-4 '+(k===part?'font-semibold underline decoration-[var(--lx-accent)]':'text-[var(--lx-text-2)]')}>{label}</button>)}
    </nav>
    {part!=='mail'&&part!=='staff'&&<p role="status" className="text-sm text-[var(--lx-text-2)]">{!f.enabled?tr('风控已关闭。个人优惠独立生效。'):f.observe?tr('仅记录命中，不拦截请求。'):tr('正在拦截命中规则的请求。')}</p>}
    {part==='risk'&&<Section title={tr('访问风控')} description={tr('按 IP 和账号分别限制每分钟请求数。0 表示不追加限制。审计日志按 risk.trigger 搜索。')}>
      <div className="flex flex-wrap gap-4 mb-5">
        <CheckRow label={tr('启用访问风控')} checked={f.enabled} onChange={enabled=>d.set({enabled})}/>
        <CheckRow label={tr('只记录，不拦截')} checked={f.observe} onChange={observe=>d.set({observe})}/>
      </div>
      <FieldGrid>
        {([['login',tr('登录')],['register',tr('注册')],['chat',tr('对话')],['payment',tr('创建订单')],['start',tr('暂停对话和下单的起始小时')],['end',tr('结束小时，同值不限时')]] as const).map(([k,label])=>
          <Field key={k} label={label}><NumberInput min={0} max={k==='start'||k==='end'?23:100000} step={1} value={f[k]} onChange={e=>d.set({[k]:Number(e.target.value)})}/></Field>)}
        <Field label={tr('时区偏移（UTC 小时）')}><NumberInput min={-12} max={14} value={f.timeOffset} onChange={e=>d.set({timeOffset:Number(e.target.value)})}/></Field>
        <CheckRow label={tr('验证邮箱后才能对话')} checked={f.requireVerifiedChat} onChange={requireVerifiedChat=>d.set({requireVerifiedChat})}/>
        <Field label={tr('限制对话与下单的语言，按空格分隔')}><TextInput placeholder="en-US zh-CN" value={f.languages} onChange={e=>d.set({languages:e.target.value})}/></Field>
        <Field label={tr('限制对话与下单的客户端，按空格分隔')}><TextInput placeholder="web android windows" value={f.platforms} onChange={e=>d.set({platforms:e.target.value})}/></Field>
        <Field label={tr('拦截 IP 或 CIDR，每行一个')}><TextArea rows={4} value={f.blocked} onChange={e=>d.set({blocked:e.target.value})}/></Field>
        <Field label={tr('对话限制词，每行一个')}><TextArea rows={4} value={f.words} onChange={e=>d.set({words:e.target.value})}/></Field>
      </FieldGrid>
    </Section>}
    {part==='orders'&&<Section title={tr('下单规则')} description={tr('金额以分为单位。过去 24 小时累计包含已支付及未过期的待支付订单。0 表示不限。')}>
      <FieldGrid>
        {([['maxOrder',tr('单笔上限')],['maxDaily',tr('24 小时累计上限')],['paymentAge',tr('注册满多少小时可下单')]] as const).map(([k,label])=><Field key={k} label={label}><NumberInput value={f[k]} min={0} step={1} max={k==='paymentAge'?8760:1000000000} onChange={e=>d.set({[k]:Number(e.target.value)})}/></Field>)}
        <CheckRow label={tr('验证邮箱后才能下单')} checked={f.requireVerified} onChange={requireVerified=>d.set({requireVerified})}/>
        {['alipay','wxpay'].map(k=><CheckRow key={k} label={k==='alipay'?tr('暂停支付宝'):tr('暂停微信支付')} checked={f.blockedMethods.split(' ').includes(k)} onChange={on=>d.set({blockedMethods:[...f.blockedMethods.split(' ').filter(v=>v&&v!==k),...(on?[k]:[])].join(' ')})}/>)}
      </FieldGrid>
    </Section>}
    {part==='people'&&<Section title={tr('个人策略')} description={tr('仅个人套餐商品享受折扣，与首单价取低。未指定到期时间时持续生效。')}>
      <FindAccount add={(id,email)=>{setNames({...names,[id]:email});if(!benefits[id])d.set({benefits:{...benefits,[id]:{chatRpm:0,discount:0,until:0,chatBlocked:false,paymentBlocked:false}}})}}/>
      {Object.entries(benefits).map(([id,b])=><fieldset key={id} className="my-5 py-3 border-t border-[var(--lx-border)] min-w-0"><legend className="px-2 break-all text-sm">{namesById(id)}</legend>
        <FieldGrid>
          <Field label={tr('优惠百分比（0–90）')}><NumberInput value={b.discount} min={0} max={90} step={1} onChange={e=>change(id,{discount:Number(e.target.value)})}/></Field>
          <Field label={tr('每分钟对话上限')}><NumberInput value={b.chatRpm} min={0} max={100000} step={1} onChange={e=>change(id,{chatRpm:Number(e.target.value)})}/></Field>
          <Field label={tr('到期时间（本地）')}><input className="max-w-full" type="datetime-local" value={b.until?new Date(b.until*1000-new Date(b.until*1000).getTimezoneOffset()*60000).toISOString().slice(0,16):''} onChange={e=>change(id,{until:e.target.value?new Date(e.target.value).getTime()/1000:0})}/></Field>
          <CheckRow label={tr('暂停对话')} checked={b.chatBlocked} onChange={chatBlocked=>change(id,{chatBlocked})}/>
          <CheckRow label={tr('暂停下单')} checked={b.paymentBlocked} onChange={paymentBlocked=>change(id,{paymentBlocked})}/>
        </FieldGrid>
        <button type="button" className="mt-3 text-sm text-red-500" onClick={()=>{const rest={...benefits};delete rest[id];d.set({benefits:rest})}}>{tr('移除')}</button>
      </fieldset>)}
    </Section>}
    {part==='mail'&&<Section title={tr('账户通知')}>
      <CheckRow label={tr('密码登录成功时通知')} checked={f.loginNotices} onChange={loginNotices=>d.set({loginNotices})}/>
      <CheckRow label={tr('通过 SMTP 通知已验证邮箱')} help={tr('包括注册、密码、绑定、停用、恢复、支付、调账和订阅变更。验证码独立发送。')} checked={f.notices} onChange={notices=>d.set({notices})}/>
    </Section>}
    {part==='staff'&&<Section title={tr('运营人员权限')} description={tr('仅对运营人员生效。审核和升级允许实际操作，用户列表与审计包含导出。')}>
      <FindAccount ops add={(id,email)=>{setNames({...names,[id]:email});if(!grants[id])d.set({grants:{...grants,[id]:[]}})}}/>
      {Object.entries(grants).map(([id,keys])=><fieldset key={id} className="my-4 border-t border-[var(--lx-border)] py-4 grid sm:grid-cols-2 gap-3 min-w-0"><legend className="px-2 text-sm break-all">{namesById(id)}</legend>
        {Object.entries(permissions).map(([k,label])=><CheckRow key={k} label={label} checked={keys.includes(k)} onChange={on=>d.set({grants:{...grants,[id]:on?[...keys,k]:keys.filter(x=>x!==k)}})}/>)}
        <button type="button" onClick={()=>{const rest={...grants};delete rest[id];d.set({grants:rest})}}>{tr('移除')}</button>
      </fieldset>)}
    </Section>}
    <SaveRow dirty={d.dirty} saving={saving} onReset={d.reset}/>
  </form>
}

export function OpsPanel({back}:{back:()=>void}){
  const state=useData<string[]>('/me/ops-access');
  const [path,setPath]=useState('');
  return <main className="p-6 h-full overflow-auto"><button onClick={back}>← {tr('返回')}</button>
    <Loaded state={state}>{keys=><nav className="flex flex-wrap gap-4 my-5">{Object.entries(permissions).filter(([k])=>keys.includes(k)).map(([k,label])=><button key={k} onClick={()=>setPath(({usage:'usage/ranking',support:'support/overview',finance:'revenue/overview'} as Record<string,string>)[k]??k)}>{label}</button>)}{!keys.length&&tr('尚未分配权限')}</nav>}</Loaded>
    {path==='review'?<ReviewQueue/>:path==='updates'?<UpdatePanel/>:path&&<ReadReport key={path} path={path}/>}</main>
}
function ReadReport({path}:{path:string}){
  const state=useData<Record<string,unknown>>('/platform/'+path);
  return <Loaded state={state}>{result=><div className="grid gap-5">
    {Object.entries(result).map(([key,value])=><section key={key} className="border rounded-xl p-4 overflow-x-auto">
      <h2 className="font-medium mb-2">{key}</h2><ReportValue value={value}/>
    </section>)}
  </div>}</Loaded>
}
function ReportValue({value}:{value:unknown}):React.ReactNode{
  if(Array.isArray(value)){
    if(!value.length)return '—';
    if(!value.every(item=>item&&typeof item==='object'))return value.join(', ');
    const columns=Array.from(new Set(value.flatMap(row=>Object.keys(row))));
    return <table className="w-full text-sm text-left"><thead><tr>{columns.map(k=><th key={k} className="p-2">{k}</th>)}</tr></thead>
      <tbody>{value.map((row,i)=><tr key={i} className="border-t">{columns.map(k=><td key={k} className="p-2 align-top"><ReportValue value={row[k]}/></td>)}</tr>)}</tbody></table>
  }
  if(value && typeof value==='object')return <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2">{Object.entries(value).map(([k,v])=><div key={k} className="contents"><dt className="opacity-70">{k}</dt><dd><ReportValue value={v}/></dd></div>)}</dl>;
  return <span className="break-words">{String(value??'—')}</span>
}

export function ReviewQueue(){
  const state=useData<{email:string;code:string}[]>('/me/reviews');
  const [busy,lock]=useState(false);
  async function decide(email:string,code:string,status:string){
    if(!window.confirm(status==='active'?tr('通过 {0} 的注册申请？',email):tr('拒绝并停用 {0}？',email)))return;
    lock(true);
    try{await runAction(()=>api('/me/reviews','POST',{code,status}),tr('审核完成'));state.reload()}finally{lock(false)}
  }
  return <Section title={tr('账号审核')} description={tr('每次列出最早的十条申请。审批码在十分钟后过期。')}>
    <button type="button" onClick={state.reload}>{tr('刷新')}</button>
    <Loaded state={state}>{items=><div>{!items.length&&<p>{tr('暂无待审核账号')}</p>}
      {items.map(v=><div key={v.code} className="flex flex-wrap items-center gap-3 py-3 border-b border-[var(--lx-border)]">
        <span className="flex-1 break-all">{v.email}</span>
        <button type="button" disabled={busy} onClick={()=>decide(v.email,v.code,'active')}>{tr('通过')}</button>
        <button type="button" disabled={busy} className="text-red-500" onClick={()=>decide(v.email,v.code,'disabled')}>{tr('拒绝')}</button>
      </div>)}</div>}</Loaded>
  </Section>
}

function FindAccount({add,ops=false}:{add:(id:string,email:string)=>void;ops?:boolean}){
 const [q,set]=useState('');
 const [items,results]=useState<{id:string;email:string;platformRole:string}[]|null>(null);
 const search=()=>runAction(async()=>{const {data}=await api<{data:NonNullable<typeof items>}>('/platform/users?limit=20&q='+encodeURIComponent(q.trim()));results(data.filter(i=>!ops||i.platformRole==='ops'))},'');
 return <div>
  <div className="flex gap-2"><TextInput className="flex-1 min-w-0" placeholder={tr('输入邮箱查找账号')} value={q} onChange={e=>{set(e.target.value);results(null)}} onKeyDown={e=>{if(e.key==='Enter'&&!e.nativeEvent.isComposing){e.preventDefault();void search()}}}/>
  <button type="button" className="text-sm rounded-full px-4 hover:bg-[var(--lx-hover)]" onClick={()=>void search()}>{tr('查找')}</button></div>
  {items?.length===0&&<p className="my-2 text-sm">{tr('没有符合条件的账号')}</p>}
  {items?.map(i=><button key={i.id} type="button" className="w-full flex justify-between gap-3 p-3 text-sm break-all hover:bg-[var(--lx-hover)]" onClick={()=>{add(i.id,i.email);results(null);set('')}}><span>{i.email}</span><span className="shrink-0">{tr('添加')}</span></button>)}
 </div>
}
