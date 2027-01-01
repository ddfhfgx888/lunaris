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

// Remember temporary server-TTS outages (e.g. upstream 404/503) for 5 minutes so continuous
// Live mode speaks immediately via browser neural TTS without wasting ~1s per turn on failed calls.
let serverSpeechBackoffUntil = 0;

export function resetServerSpeechBackoff() {
  serverSpeechBackoffUntil = 0;
}

/**
 * Split text into natural sentence chunks (<= 160 chars) so Chrome's Web Speech Synthesis
 * never hits its ~15-second pause bug on long Chinese/English replies.
 */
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
      // Split overly long sentence on commas/spaces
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

/**
 * Play spoken audio for text.
 * 1) Attempts server `/api/v1/speech` first (with optional MediaStream capture for Live2D FFT lip-sync).
 * 2) Automatically falls back to chunked browser Web Speech Synthesis (`window.speechSynthesis`) if server TTS
 *    is unavailable, with Chrome cancel/watchdog safeguards so continuous Live mode always resumes listening.
 */
export async function playSpeech(
  rawText: string,
  opts: {
    voice?: string;
    signal?: AbortSignal;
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

  if (opts.preferServer !== false && (opts.captureStream || Date.now() >= serverSpeechBackoffUntil)) {
    try {
      const r = await apiRaw('/speech', {
        method: 'POST',
        signal: opts.signal,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text: clean, voice: opts.voice || prefs.get('voice', 'alloy') }),
      });
      if (r.ok) {
        const blob = await r.blob();
        if (stopped || opts.signal?.aborted) return { stop: () => {}, backend: 'server' };
        if (!blob.size || blob.type.includes('json') || blob.type.includes('html')) throw new Error('Invalid speech response');
        resetServerSpeechBackoff();
        const url = URL.createObjectURL(blob);
        const audio = new Audio(url);
        let ctx: AudioContext | null = null;
        let stream: MediaStream | undefined;

        if (opts.captureStream) {
          try {
            ctx = new AudioContext();
            // Never route speaker audio through a suspended context.
            if (ctx.state !== 'running') {
              await Promise.race([ctx.resume(), new Promise(resolve => setTimeout(resolve, 250))]);
            }
            if (ctx.state !== 'running') throw new Error('AudioContext suspended');
            const src = ctx.createMediaElementSource(audio);
            const dest = ctx.createMediaStreamDestination();
            src.connect(ctx.destination);
            src.connect(dest);
            stream = dest.stream;
            void ctx.resume().catch(() => {});
          } catch {
            if (ctx) void ctx.close().catch(() => {});
            ctx = null;
            stream = undefined;
          }
        }

        const releaseResources = () => {
          audio.pause();
          audio.src = '';
          URL.revokeObjectURL(url);
          if (ctx) {
            void ctx.close().catch(() => {});
            ctx = null;
          }
        };

        const cleanup = () => {
          if (stopped) return;
          stopped = true;
          releaseResources();
          opts.onEnd?.();
        };

        audio.onended = cleanup;
        audio.onerror = cleanup;
        try {
          if (opts.signal?.aborted) { releaseResources(); return { stop: () => {}, backend: 'server' }; }
          await audio.play();
          opts.onStart?.({ backend: 'server', stream });
          return { stop: cleanup, backend: 'server', stream };
        } catch (playErr) {
          releaseResources();
          throw playErr;
        }
      }
      if (r.status === 404 || r.status === 502 || r.status === 503) {
        serverSpeechBackoffUntil = Date.now() + 5 * 60_000;
      }
    } catch {
      if (opts.signal?.aborted) return { stop: () => {}, backend: 'server' };
      serverSpeechBackoffUntil = Date.now() + 60_000;
    }
  }

  if (stopped || opts.signal?.aborted) return { stop: () => {}, backend: 'browser' };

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
    if (watchdog) {
      clearTimeout(watchdog);
      watchdog = null;
    }
    if (startTimer) {
      clearTimeout(startTimer);
      startTimer = null;
    }
    opts.onEnd?.();
  };

  const stop = () => {
    if (stopped) return;
    stopped = true;
    if (watchdog) {
      clearTimeout(watchdog);
      watchdog = null;
    }
    if (startTimer) {
      clearTimeout(startTimer);
      startTimer = null;
    }
    try {
      synth.cancel();
    } catch {
      /* ignore */
    }
    opts.onEnd?.();
  };

  const speakIndex = (idx: number) => {
    if (stopped) return;
    if (idx >= chunks.length) {
      finish();
      return;
    }
    const piece = chunks[idx];
    const utter = new SpeechSynthesisUtterance(piece);
    const voice = pickBrowserVoice(piece);
    if (voice) {
      utter.voice = voice;
      utter.lang = voice.lang;
    } else {
      utter.lang = /[\u4e00-\u9fff]/.test(piece) ? 'zh-CN' : 'en-US';
    }
    utter.rate = 1.04;
    utter.pitch = 1.02;

    if (watchdog) clearTimeout(watchdog);
    // Conservative timeout per chunk (~250ms/char + 6s buffer) so Chrome can never hang Live mode forever
    const maxChunkMs = Math.max(8000, Math.min(35000, piece.length * 260 + 6000));
    watchdog = setTimeout(() => {
      if (!stopped && !synth.speaking && !synth.pending) {
        speakIndex(idx + 1);
      } else if (!stopped) {
        try {
          synth.cancel();
        } catch {
          /* ignore */
        }
        speakIndex(idx + 1);
      }
    }, maxChunkMs);

    let advanced = false;
    const next = () => {
      if (advanced || stopped) return;
      advanced = true;
      if (watchdog) {
        clearTimeout(watchdog);
        watchdog = null;
      }
      speakIndex(idx + 1);
    };

    utter.onend = next;
    utter.onerror = next;
    try {
      synth.speak(utter);
    } catch {
      next();
    }
  };

  opts.onStart?.({ backend: 'browser' });

  const needsCancelDelay = synth.speaking || synth.pending;
  if (needsCancelDelay) {
    try {
      synth.cancel();
    } catch {
      /* ignore */
    }
    startTimer = setTimeout(() => {
      startTimer = null;
      speakIndex(0);
    }, 45);
  } else {
    speakIndex(0);
  }

  return { stop, backend: 'browser' };
}
