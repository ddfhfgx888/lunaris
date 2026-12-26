import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { runInNewContext } from 'node:vm';
import { LANGS, PAGES, renderPage } from './pages.mjs';

test('navigation, help and legal pages in both languages',()=>{
  for(const lang of LANGS)for(const page of PAGES){
    const html=renderPage(page,lang,x=>'/site-assets/'+x);
    for(const path of ['help','privacy','terms'])assert.ok(html.includes('href="'+(lang==='zh'?'/':'/en/')+path+'/"'));
    if(page.id==='help')assert.match(html,/data-help-search[\s\S]*support=1/);
  }
});

async function site(page,branding={}){
  const events={};
  const items=['验证码','订单付款','密码'].map(textContent=>({textContent}));
  const bar={style:{setProperty(){}}};
  const policy={};
  const empty={};
  const input={addEventListener(k,fn){events[k]=fn}};
  const elements={'.bar':bar,'[data-menu]':input,'[data-help-search]':input,'[data-no-help]':empty,'[data-policy]':policy};
  const document={documentElement:{lang:'zh-CN',dataset:{page},style:{removeProperty(){}}},querySelector:k=>elements[k]??null,querySelectorAll:k=>k==='.guide details'?items:[],addEventListener(){}};
  runInNewContext(readFileSync(new URL('./site.js',import.meta.url),'utf8'),{
    document,navigator:{userAgent:''},location:{hash:''},scrollY:0,addEventListener(){},AbortController,setTimeout,clearTimeout,
    MutationObserver:class{observe(){}},fetch:async()=>({ok:true,json:async()=>({...branding,plans:[]})})
  });
  await new Promise(resolve=>setImmediate(resolve));
  return {events,items,policy,empty};
}

test('filter articles, show no results and clear the filter',async()=>{
  const {events,items,empty}=await site('help');
  const search=value=>events.input({target:{value}});
  search('订单');assert.deepEqual(items.map(x=>x.hidden),[true,false,true]);
  search('xyz');assert.equal(empty.hidden,false);
  search('');assert.equal(empty.hidden,true);assert.ok(items.every(x=>!x.hidden));
});

test('policy overrides and untrusted text remain plain text',async()=>{
  const {policy}=await site('terms',{termsText:'{operator} / {contact}',operator:'<img>',contact:'help@example.test'});
  assert.equal(policy.textContent,'<img> / help@example.test');
  const privacy=await site('privacy',{retention:'30 days'});
  assert.match(privacy.policy.textContent,/30 days/);
});
