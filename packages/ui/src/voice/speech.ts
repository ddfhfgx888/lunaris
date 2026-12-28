import { apiRaw, prefs } from '../lib/api';

export function stripSpeechMarkup(text: string): string {
  return text
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/`([^`]+)`/g, '$1')
    .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
    .replace(/[#*_~>|]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
}

export interface SpeechHandle {
  stop: () => void;
  backend: 'server' | 'browser';
  stream?: MediaStream;
}

let serverSpeechBackoffUntil = 0;

export function resetServerSpeechBackoff() {
  serverSpeechBackoffUntil = 0;
}

export function splitSpeechChunks(clean: string, maxLen = 160): string[] {
  const parts = clean
    .split(/(?<=[。！？!?;；\n])\s*/)
    .map(s => s.trim())
    .filter(Boolean);
  if (!parts.length) return clean.trim() ? [clean.trim()] : [];
  const chunks: string[] = [];
  let buf = '';
  for (const part of parts) {
    if (buf && buf.length + part.length + 1 > maxLen) {
      chunks.push(buf);
      buf = '';
    }
    if (part.length <= maxLen) {
      buf = buf ? `${buf} ${part}` : part;
    } else {
      if (buf) {
        chunks.push(buf);
        buf = '';
      }
      const sub = part.split(/(?<=[，,、：:])\s*/).filter(Boolean);
      let cur = '';
      for (const s of sub) {
        if (cur && cur.length + s.length > maxLen) {
          chunks.push(cur);
          cur = s;
        } else {
          cur += s;
        }
      }
      if (cur) chunks.push(cur);
    }
  }
  if (buf) chunks.push(buf);
  return chunks;
}

function pickBrowserVoice(text: string): SpeechSynthesisVoice | null {
  if (typeof window === 'undefined' || !('speechSynthesis' in window)) return null;
  const voices = window.speechSynthesis.getVoices();
  if (!voices.length) return null;
  const hasZh = /[\u4e00-\u9fff]/.test(text);
  const langPrefix = hasZh ? 'zh' : 'en';
  const matches = voices.filter(v => v.lang.toLowerCase().startsWith(langPrefix));
  if (!matches.length) return voices[0] ?? null;
  const preferred = matches.find(v =>
    /xiaoxiao|yunxi|tingting|meijia|sinji|natural|neural|google|samantha|aria|jenny/i.test(v.name),
  );
  return preferred ?? matches[0];
}

export async function playSpeech(
  rawText: string,
  opts: {
    voice?: string;
    preferServer?: boolean;
    captureStream?: boolean;
    onStart?: (info: { backend: 'server' | 'browser'; stream?: MediaStream }) => void;
    onEnd?: () => void;
  } = {},
): Promise<SpeechHandle> {
  const clean = stripSpeechMarkup(rawText).slice(0, 4000);
  if (!clean) {
    opts.onEnd?.();
    return { stop: () => {}, backend: 'browser' };
  }

  let stopped = false;

  if (opts.preferServer !== false && Date.now() >= serverSpeechBackoffUntil) {
    try {
      const r = await apiRaw('/speech', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text: clean, voice: opts.voice || prefs.get('voice', 'alloy') }),
      });
      if (r.ok) {
        const blob = await r.blob();
        if (stopped) return { stop: () => {}, backend: 'server' };
        const url = URL.createObjectURL(blob);
        const audio = new Audio(url);
        const cleanup = () => {
          if (stopped) return;
          stopped = true;
          audio.pause();
          audio.src = '';
          URL.revokeObjectURL(url);
          opts.onEnd?.();
        };
        audio.onended = cleanup;
        audio.onerror = cleanup;
        opts.onStart?.({ backend: 'server' });
        await audio.play();
        return { stop: cleanup, backend: 'server' };
      }
      if (r.status === 404 || r.status === 502 || r.status === 503) {
        serverSpeechBackoffUntil = Date.now() + 5 * 60_000;
      }
    } catch {
      serverSpeechBackoffUntil = Date.now() + 60_000;
    }
  }

  if (stopped) return { stop: () => {}, backend: 'browser' };

  if (typeof window === 'undefined' || !('speechSynthesis' in window)) {
    opts.onEnd?.();
    return { stop: () => {}, backend: 'browser' };
  }

  const synth = window.speechSynthesis;
  const chunks = splitSpeechChunks(clean);
  if (!chunks.length) {
    opts.onEnd?.();
    return { stop: () => {}, backend: 'browser' };
  }

  let watchdog: ReturnType<typeof setTimeout> | null = null;
  let startTimer: ReturnType<typeof setTimeout> | null = null;

  const finish = () => {
    if (stopped) return;
    stopped = true;
    if (watchdog) { clearTimeout(watchdog); watchdog = null; }
    if (startTimer) { clearTimeout(startTimer); startTimer = null; }
    opts.onEnd?.();
  };

  const stop = () => {
    if (stopped) return;
    stopped = true;
    if (watchdog) { clearTimeout(watchdog); watchdog = null; }
    if (startTimer) { clearTimeout(startTimer); startTimer = null; }
    try { synth.cancel(); } catch { /* ignore */ }
    opts.onEnd?.();
  };

  const speakIndex = (idx: number) => {
    if (stopped) return;
    if (idx >= chunks.length) { finish(); return; }
    const piece = chunks[idx];
    const utter = new SpeechSynthesisUtterance(piece);
    const voice = pickBrowserVoice(piece);
    if (voice) { utter.voice = voice; utter.lang = voice.lang; }
    else { utter.lang = /[\u4e00-\u9fff]/.test(piece) ? 'zh-CN' : 'en-US'; }
    utter.rate = 1.04;
    utter.pitch = 1.02;
    if (watchdog) clearTimeout(watchdog);
    const maxChunkMs = Math.max(8000, Math.min(35000, piece.length * 260 + 6000));
    watchdog = setTimeout(() => {
      if (!stopped) {
        try { synth.cancel(); } catch { /* ignore */ }
        speakIndex(idx + 1);
      }
    }, maxChunkMs);
    let advanced = false;
    const next = () => {
      if (advanced || stopped) return;
      advanced = true;
      if (watchdog) { clearTimeout(watchdog); watchdog = null; }
      speakIndex(idx + 1);
    };
    utter.onend = next;
    utter.onerror = next;
    try { synth.speak(utter); } catch { next(); }
  };

  opts.onStart?.({ backend: 'browser' });
  if (synth.speaking || synth.pending) {
    try { synth.cancel(); } catch { /* ignore */ }
    startTimer = setTimeout(() => { startTimer = null; speakIndex(0); }, 45);
  } else {
    speakIndex(0);
  }
  return { stop, backend: 'browser' };
}
