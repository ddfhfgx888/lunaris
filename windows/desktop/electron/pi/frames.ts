/**
 * Pi RPC 的帧：stdout 是严格的 JSONL，只能按 LF（0x0A）切分，行尾可选的 CR 要去掉。
 * 不能用 Node 的 readline——它还会在 U+2028 / U+2029 处断行，而这两个字符在 JSON 字符串里是合法内容。
 * 在字节层面切分，避免多字节字符被 chunk 边界劈开。
 */
export class LfFramer {
  private buf: Buffer = Buffer.alloc(0);

  /** 喂入一块数据，返回其中已经完整的行（不含换行符、不含空行）。 */
  push(chunk: Buffer | Uint8Array): string[] {
    this.buf = this.buf.length ? Buffer.concat([this.buf, chunk]) : Buffer.from(chunk);
    const lines: string[] = [];
    for (;;) {
      const i = this.buf.indexOf(0x0a);
      if (i < 0) break;
      let line = this.buf.subarray(0, i).toString('utf8');
      this.buf = this.buf.subarray(i + 1);
      if (line.endsWith('\r')) line = line.slice(0, -1);
      if (line.trim()) lines.push(line);
    }
    return lines;
  }

  /** 进程结束时剩下的、没有换行结尾的半行。 */
  rest(): string { const s = this.buf.toString('utf8').trim(); this.buf = Buffer.alloc(0); return s; }
}
