import {rolldown} from 'rolldown';
import {execFileSync} from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';

const root=path.resolve(import.meta.dirname,'..');
const dest=path.join(import.meta.dirname,'dist');
const agent=path.join(root,'windows/desktop/agent');
const {dependencies}=JSON.parse(fs.readFileSync(path.join(agent,'package.json'),'utf8'));
fs.mkdirSync(dest,{recursive:true});
const build=await rolldown({input:path.join(import.meta.dirname,'lunaris.mjs'),platform:'node'});
try{
  await build.write({file:path.join(dest,'lunaris.mjs'),format:'esm',banner:'#!/usr/bin/env node'});
}finally{await build.close()}
for(const source of ['windows/desktop/agent/launch.mjs','infra/sandbox/pi/lunaris-guard.ts','infra/sandbox/pi/command-safety.ts','cli/README.zh-CN.md']){
  fs.copyFileSync(path.join(root,source),path.join(dest,path.basename(source)));
}
fs.writeFileSync(path.join(dest,'package.json'),JSON.stringify({
  name:'lunaris-code',version:'0.1.0',private:true,type:'module',bin:{lunaris:'lunaris.mjs'},
  engines:{node:'>=22.19'},dependencies,files:['npm-shrinkwrap.json','lunaris.mjs','launch.mjs','lunaris-guard.ts','command-safety.ts','README.zh-CN.md']
},null,2));
const lock=JSON.parse(fs.readFileSync(path.join(agent,'package-lock.json'),'utf8'));
for(const entry of [lock,lock.packages['']])Object.assign(entry,{name:'lunaris-code',version:'0.1.0'});
fs.writeFileSync(path.join(dest,'npm-shrinkwrap.json'),JSON.stringify(lock,null,2));
execFileSync(process.execPath,[process.env.npm_execpath,'pack','--ignore-scripts'],{cwd:dest,stdio:'inherit'});
