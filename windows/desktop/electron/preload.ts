import { contextBridge, ipcRenderer } from 'electron';
import type { LunarisBridge } from './bridge.ts';

const invoke = <T,>(channel: string, ...args: unknown[]) => ipcRenderer.invoke(channel, ...args) as Promise<T>;
const listen = <T,>(channel: string, cb: (v: T) => void) => {
  const fn = (_: unknown, v: T) => cb(v);
  ipcRenderer.on(channel, fn);
  return () => { ipcRenderer.off(channel, fn); };
};

const bridge: LunarisBridge = {
  info: () => invoke('app:info'),
  boot: () => invoke('app:boot'),
  preview: html => invoke('preview:put', html),
  settings: { update: patch => invoke('settings:update', patch) },
  prefs: {
    set: (key, value) => ipcRenderer.send('prefs:set', key, value),
    remove: key => ipcRenderer.send('prefs:remove', key),
  },
  auth: {
    clear: () => invoke('auth:clear'),
    onSignedOut: cb => listen<void>('auth:signed-out', () => cb()),
  },
  oauth: { google: (provider?: string) => invoke('oauth:google', provider) },
  openExternal: url => invoke('shell:open-external', url),
  appMenu: (x, y) => ipcRenderer.send('menu:app', x, y),
  onShellOpen: cb => listen('shell:open', cb),
  window: { setOverlay: (color, symbol) => ipcRenderer.send('win:set-overlay', color, symbol) },
  agent: {
    get: () => invoke('agent:get'),
    setEnabled: on => invoke('agent:set-enabled', on),
    addRoot: () => invoke('agent:add-root'),
    pickFolder: () => invoke('agent:pick-folder'),
    removeRoot: root => invoke('agent:remove-root', root),
    setRemote: patch => invoke('agent:set-remote', patch),
    stopRemote: () => invoke('agent:stop-remote'),
    reconnect: () => invoke('agent:reconnect'),
    setMode: (tool, mode) => invoke('agent:set-mode', tool, mode),
    mcpAdd: input => invoke('agent:mcp-add', input),
    mcpRemove: name => invoke('agent:mcp-remove', name),
    mcpToggle: (name, on) => invoke('agent:mcp-toggle', name, on),
    mcpRestart: name => invoke('agent:mcp-restart', name),
    installRuntime: id => invoke('agent:install-runtime', id),
    installCli: () => invoke('agent:install-cli'),
    syncSkills: () => invoke('skills:sync'),
    onRuntimeProgress: cb => listen('agent:runtime-progress', cb),
    onState: cb => listen('agent:state', cb),
    onConfirm: cb => listen('agent:confirm', cb),
    answer: (id, answer) => ipcRenderer.send('agent:confirm-answer', id, answer),
  },
  importer: {
    scan: () => invoke('import:scan'),
    readSource: sourceId => invoke('import:read-source', sourceId),
    pickFolder: () => invoke('import:pick-folder'),
  },
  updater: {
    get: () => invoke('updater:get'),
    check: (manual = false) => invoke('updater:check', manual),
    install: () => invoke('updater:install'),
    onState: cb => listen('updater:state', cb),
  },
};

contextBridge.exposeInMainWorld('lunaris', bridge);
