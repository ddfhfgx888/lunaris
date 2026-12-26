import {useState} from 'react';
import {api} from '../lib/api';
import {tr} from '../i18n';
import {useData,runAction} from './AdminUi';

export function OfficeBinding(){
  const path='/me/office';
  const state=useData<{enabled:boolean;linked:boolean}>(path);
  const [code,setCode]=useState('');
  const [busy,setBusy]=useState(false);
  const data=state.data;
  if(!data?.enabled&&!data?.linked)return null;
  async function change(remove:boolean){
    if(remove&&!window.confirm(tr('确认解除工作助手绑定？')))return;
    setBusy(true);
    try{await runAction(async()=>{
      if(remove){await api(path,'DELETE');setCode('');state.reload()}
      else setCode((await api<{code:string}>(path,'POST',{})).code)
    },tr('已完成'))}finally{setBusy(false)}
  }
  return <section className="my-5 grid gap-3 text-sm">
    <h3 className="font-medium">{tr('钉钉工作助手')}</h3>
    {data.linked?<p>{tr('已绑定，可在单聊中发送「额度」或「待办」。')}</p>:code&&<>
      <p>{tr('请在五分钟内将下方指令私发给企业机器人，切勿发到群里。')}</p>
      <code className="p-3 select-all rounded-lg bg-[var(--lx-hover)]">{tr('绑定 {0}',code)}</code>
      <button onClick={state.reload}>{tr('检查绑定状态')}</button>
    </>}
    <button className="justify-self-start border rounded-xl px-3 py-2" disabled={busy} onClick={()=>change(data.linked)}>{data.linked?tr('解除绑定'):tr('生成绑定码')}</button>
  </section>
}
