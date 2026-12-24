import assert from 'node:assert/strict';
import { test } from 'node:test';
import { draftText } from '../src/lib/inputDraft.ts';
import { evalFormula } from '../src/lib/formula.ts';
import { supportBottom } from '../src/lib/supportBottom.ts';

const parse = (s: string) => s.split(/[,，\s]+/).filter(Boolean);
const format = (v: string[]) => v.join(', ');

test('逐字输入逗号分隔的列表时原文不被改掉', () => {
  let text = '', value: string[] = [];
  for (const ch of 'openai, kimi') {
    text = draftText(text, value, parse, format) + ch;
    value = parse(text);
  }
  assert.equal(draftText(text, value, parse, format), 'openai, kimi');
  assert.deepEqual(value, ['openai', 'kimi']);
  // 外面的值变了（载入、重置）就跟着变
  assert.equal(draftText(text, ['glm'], parse, format), 'glm');
});

test('公式：自己引用自己不会死循环', () => {
  assert.equal(evalFormula('=A1+1', { A1: '=A1+1' }), '#CYCLE');
  assert.equal(evalFormula('=SUM(A1:A3)', { A1: '1', A2: '=B1', A3: '3', B1: '=SUM(A1:A3)' }), '#CYCLE');
});

test('客服按钮让开输入框', () => {
  const at = (left: number, right: number, top: number, bottom: number) => ({ left, right, top, bottom });
  assert.equal(supportBottom(at(100, 900, 560, 690), 900, 700), 148); // 输入框在底部：放到它上方
  assert.equal(supportBottom(at(300, 884, 200, 520), 900, 640), 20); // 居中且下方有空间：留在角落
  assert.equal(supportBottom(at(300, 884, 200, 590), 900, 640), 448); // 居中但长高了：移到上方
  assert.equal(supportBottom(at(300, 1000, 560, 690), 1280, 700), 20); // 输入框够不到右边
  assert.equal(supportBottom(at(0, 360, 20, 700), 360, 740), 640); // 展开占满时不移出屏幕
});

test('公式：求和、负数引用、连环引用', () => {
  assert.equal(evalFormula('=SUM(A1:A3)', { A1: '1', A2: '2', A3: '=A1+A2' }), '6');
  assert.equal(evalFormula('=5-A1', { A1: '-3' }), '8');
  const cells: Record<string, string> = { A1: '1' };
  for (let i = 2; i <= 24; i++) cells[`A${i}`] = `=SUM(A1:A${i - 1})`;
  assert.equal(evalFormula('=A24', cells), String(2 ** 22));
  assert.equal(evalFormula('=alert(1)', {}), '#ERR');
});
