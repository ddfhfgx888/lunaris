import {useState} from 'react';
import {tr} from '../i18n';
import {api} from '../lib/api';
import {SwitchRow, Field, FieldGrid, Loaded, NumberInput, StatusBadge, Tabs, TextArea, runAction, SaveRow, Section, useData, useDraft} from './AdminUi';
import {Button} from './Button';

const url='/platform/operator';
const labels:Record<string,string>={
 library:tr('每日联网更新模型库'),price:tr('调整模型输入和输出单价'),
 approve:tr('通过无风险记录的注册申请'),restrict:tr('临时限制高风险账号对话和付款'),
 credits:tr('发放充值卡'),reset:tr('发放额度重置卡'),
 plan:tr('调整个人套餐售价'),sale:tr('安排限时特价'),
};
const errors:Record<string,string>={offline:tr('未配置独立模型'),ai:tr('模型未返回有效决策'),library:tr('预设更新失败'),prices:tr('价格同步失败'),skipped:tr('已跳过失效或超限操作'),data:tr('读取运营数据失败'),timeout:tr('超时')};
type Policy={enabled:boolean;grants:Record<string,boolean>;brief:string;limit:number;gift:number;discount:number;hours:number;markup:number;change:number};
type Choice={kind:string;target:string;label?:string;before?:number;after?:number;output?:number;newOutput?:number};
type Run={id:number;active?:Record<string,string>;started:string;finished?:string;preview:boolean;report?:{library?:number;prices?:number;sources?:string[];problems?:string[];candidates:number;choices?:Choice[]}};
type Data={policy:Policy;runs:Run[];model:string;ready:boolean;currency:string};
export function AdminOperator(){
 const state=useData<Data>(url);
 return <Loaded state={state}>{data=><Editor data={data} reload={state.reload}/>}</Loaded>
}
function Editor({data,reload}:{data:Data;reload:()=>void}){
 const d=useDraft(data.policy),f=d.v!;
 const [busy,setBusy]=useState(false);
 const [tab,select]=useState<'auth'|'limits'|'log'>('auth');
 const action=async (mode:'save'|'preview'|'run')=>{
   setBusy(true);
   try{
    if(await runAction(()=>mode==='save'?api(url,'PUT',f):api(url,'POST',{preview:mode==='preview'}),mode==='save'?tr('已保存'):tr('运行结束'))){
     if(mode!=='save')select('log');
     reload();
    }
   }finally{setBusy(false)}
 };
 const stop=async(run:number,target:string)=>{if(await runAction(()=>api(url,'DELETE',{run,target}),tr('已提前结束')))reload()};
 return <div className="space-y-5">
 <Section title={data.ready?data.model:tr('未配置独立模型')} description={data.ready?tr('独立运行，不占用用户额度。每 24 小时执行一次。'):tr('配置 LUNARIS_OPS_AI_URL 和 LUNARIS_OPS_AI_MODEL 后可自主决策。联网更新可独立运行。')} actions={<StatusBadge tone={data.ready && f.enabled ? 'success' : 'neutral'}>{data.ready ? (f.enabled ? tr('运行中') : tr('已暂停')) : tr('未配置')}</StatusBadge>}>
 <div className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-4 py-3">
 <SwitchRow label={tr('启用每日运营')} checked={f.enabled} onChange={enabled=>d.set({enabled})}/>
 </div>
 <div className="flex flex-wrap items-center gap-2.5 mt-4">
 <Button size="sm" variant="quiet" disabled={busy||d.dirty} onClick={()=>action('preview')}>{tr('只预演')}</Button>
 <Button size="sm" variant="primary" disabled={busy||!f.enabled||d.dirty} onClick={()=>action('run')}>{busy?tr('处理中…'):tr('立即执行')}</Button>
 {data.runs[0]&&<span className="text-xs text-[var(--lx-text-2)]">{tr('上次运行 {0}',new Date(data.runs[0].started).toLocaleString())}</span>}
 <span className="text-xs text-[var(--lx-text-2)]">{d.dirty?tr('请先保存更改'):tr('预演仅使用已有数据')}</span>
 </div>
 </Section>
 <Tabs label={tr('次属运营')} value={tab} onChange={select} items={[{id:'auth',label:tr('授权范围')},{id:'limits',label:tr('策略与预算')},{id:'log',label:tr('运行记录')}]} />
 {tab==='auth'&&<Section title={tr('允许自动执行的操作')} description={tr('仅向已验证的新用户发放一张欢迎卡。24 小时内触发风控至少三次才可限制账号。')} actions={<Button size="sm" variant="quiet" onClick={()=>d.set({grants:Object.fromEntries(Object.keys(labels).map(k=>[k,true]))})}>{tr('全部授权')}</Button>}>
 <div className="grid gap-3 sm:grid-cols-2">{Object.entries(labels).map(([k,label])=><div key={k} className="rounded-xl border border-[var(--lx-border)] bg-[var(--lx-bg)] px-3.5 py-2.5"><SwitchRow label={label} checked={!!f.grants[k]} onChange={v=>d.set({grants:{...f.grants,[k]:v}})}/></div>)}</div>
 <p className="mt-4 text-xs leading-5 text-[var(--lx-text-2)]">{tr('从 LiteLLM、models.dev 和 OpenRouter 获取模型信息。仅同步预设与参考价，不自动开放新渠道。')}</p>
 </Section>}
 {tab==='limits'&&<Section title={tr('运营策略')} description={tr('仅发送运营指令和匿名候选数据。不要在指令中填写密钥或个人信息。')}>
 <Field label={tr('运营指令')}><TextArea rows={3} value={f.brief} onChange={e=>d.set({brief:e.target.value})}/></Field>
 <FieldGrid>{([['limit',tr('24 小时内最多执行次数'),1,100],['gift',tr('单张充值卡面额')+' · '+data.currency,0.01,1000],['discount',tr('特价减免比例 (%)'),1,90],['hours',tr('特价或限制时长（小时）'),1,168],['markup',tr('参考价加价比例 (%)'),0,500],['change',tr('单次调价上限 (%)'),1,50]] as const).map(([k,name,min,max])=><Field key={k} label={name}><NumberInput min={min} max={max} step={k==='gift'?0.01:1} value={f[k]} onChange={e=>d.set({[k]:Number(e.target.value)})}/></Field>)}</FieldGrid>
 </Section>}
 {tab==='log'&&<Section title={tr('最近 20 次运行')} actions={<Button size="sm" variant="quiet" onClick={reload}>{tr('刷新')}</Button>}>
 {!data.runs.length&&<p className="text-sm text-[var(--lx-text-2)]">{tr('暂无运行记录')}</p>}
 {data.runs.map(r=><div key={r.id} className="text-sm space-y-1.5 py-3 border-b last:border-b-0 border-[var(--lx-border)] break-words">
 <strong>{new Date(r.started).toLocaleString()} · {r.preview?tr('预演'):tr('正式执行')}</strong>
 {r.report?<><p>{r.report.sources?.length?<span className="block text-xs text-[var(--lx-text-2)] my-1">{r.report.sources.map(v=>v==='litellm'?'LiteLLM':v==='openrouter'?'OpenRouter':v).join(' · ')}</span>:null} {tr('预设 {0} · 价格 {1} · 候选 {2} · 已选 {3}',r.report.library??0,r.report.prices??0,r.report.candidates,r.report.choices?.length??0)}</p>
 {r.report.problems?.map((v,i)=><p key={i} className="text-[var(--lx-danger-text)]">{errors[v]??v}</p>)}
 {r.report.choices?.map(c=><p key={c.target} className="flex flex-wrap items-center gap-2">{labels[c.kind]} · {c.label||c.target} {c.before!=null&&<>{c.before} → {c.after} {c.kind==='price'?'/ '+c.output+' → '+c.newOutput:tr('分')}</>}{c.kind==='credits'&&data.currency+' '+c.after}{c.kind==='restrict'&&tr('{0} 小时',c.after??0)} {r.active?.[c.target]&&<><span>{tr('{0} 到期',new Date(r.active[c.target]).toLocaleString())}</span><Button size="sm" variant="ghost" onClick={()=>stop(r.id,c.target)}>{tr('提前结束')}</Button></>}</p>)}</>:<p>{Date.now()-Date.parse(r.started)>300000?tr('运行中断'):tr('处理中…')}</p>}
 </div>)}</Section>}
 {d.dirty&&<SaveRow dirty saving={busy} onReset={d.reset} onSave={()=>action('save')}/>}
 </div>
}
