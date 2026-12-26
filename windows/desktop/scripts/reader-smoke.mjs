import {build} from 'esbuild';
import {execFile} from 'node:child_process';
import {promisify} from 'node:util';
import electron from 'electron';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

const dir=fs.mkdtempSync(path.join(os.tmpdir(),'lunaris-reader-'));
try{
 const outfile=path.join(dir,'reader.cjs');
 await build({platform:'node',bundle:true,format:'cjs',outfile,external:['electron'],stdin:{
   resolveDir:import.meta.dirname,contents: String.raw`
   import {app} from 'electron';
   import assert from 'node:assert/strict';
   import {renderDocument,readPublicPage,closeReader} from '../electron/reader.ts';
   const signal=new AbortController().signal;
   app.whenReady().then(async()=>{
     await assert.rejects(readPublicPage(new URL('https://127.0.0.1/'),signal),/Public addresses/);
     const html='<h1>Reader test</h1><a href="/docs">Guide</a><form>Private data</form><script>document.body.innerText="ranScript"</script>';
     const result=await renderDocument(new URL('https://example.invalid/'),html,signal,false);
     assert.match(result,/Reader test/);
     assert.ok(result.includes('https://example.invalid/docs'));
     assert.doesNotMatch(result,/Private data|ranScript/);
     closeReader();app.exit(0);
   }).catch(e=>{console.error(e);app.exit(1)});
   `
 }});
 const env={...process.env};
 delete env.ELECTRON_RUN_AS_NODE;
 await promisify(execFile)(electron,['--user-data-dir='+path.join(dir,'data'),outfile],{timeout:25000,windowsHide:true,env});
 console.log('Chromium reader smoke test passed.');
}finally{fs.rmSync(dir,{recursive:true,force:true,maxRetries:5})}
