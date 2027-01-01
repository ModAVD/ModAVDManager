// The rules of docs/ui-text.md that a machine can check, for the texts of the desktop page (test_copy.mjs) and of the phone
// page (test_phone_copy.mjs).

const HOLE = '\u0001'; // stands for a name or a number in a text
const holes = (n) => Array.from({ length: n }, () => HOLE);
// [id, text] of every text, those in groups included (strip.group.starting). A text that takes the names of several
// instances is looked at with one and with two of them.
export const flat = (part, path = '') => Object.entries(part).flatMap(([key, value]) => {
  if (typeof value === 'function') return [value(...holes(Math.max(1, value.length))), ...(path === 'done.' && value.length === 1 ? [value(holes(2))] : [])].map((text) => [path + key, text]);
  return typeof value === 'object' ? flat(value, `${path}${key}.`) : [[path + key, value]];
});

// words of the spoken language, and what this page calls differently
const SPOKEN = /好了|掉了|没|开着|关着|开起来|开不了|关不了|用不了|连不上|打不开|装不上|(?<!查)看(原因|办法|详情|占用)|装好|卸掉|关掉|去掉|删掉|清掉|换成|改成|接着|走代理|哪台|这台(?!电脑)|那台|几台|弄|搬|拿|腾出|试试|看看|一下|自己|别(?=在|用|让|把)|不让|怎么|咱|呗|啦|吧(?=$|。)|呢(?=$|。)|就能|就行|也行|都行|搞|老是|没事/;
const NOT_OURS = ['目录', '数据盘', '无头', '整理磁盘', '保活', '创建', '登陆', '帐号', '其它', '扫码'];

// mistakes: what is wrong with [id, text] pairs, one line each
export function mistakes(texts) {
  const wrong = [];
  for (const [id, text] of texts) {
    const say = (rule) => wrong.push(`${id}: ${rule}: ${text.replaceAll(HOLE, '{…}')}`);
    if (typeof text !== 'string') { wrong.push(id); continue; }
    if (SPOKEN.test(text)) say(`F, spoken: ${SPOKEN.exec(text)[0]}`);
    if (text !== '知道了' && /了(?=[，。；「」）]|$)/.test(text)) say('F, 了');
    if (/我们|您/.test(text)) say('B3');
    if (/[！!]|抱歉|对不起/.test(text)) say('B4');
    if (text.split(/[。；]/).some((s) => (s.match(/请/g) || []).length > 1)) say('B5, two 请 in a sentence');
    for (const word of NOT_OURS) if (text.includes(word)) say(`E, ${word}`);
    const stops = (text.match(/。/g) || []).length;
    if (stops === 1 && text.endsWith('。')) say('G1, one sentence takes no full stop');
    if (stops && !/[。：]$/.test(text)) say('G1, two sentences: each takes one'); // a colon: what follows it is on the page
    if (/[\u4e00-\u9fff][A-Za-z0-9]|[A-Za-z0-9][\u4e00-\u9fff]/.test(text)) say('G3, a space between Chinese and Latin or digits');
    if (/[两三四五六七八九十][台个次种项步分秒条]/.test(text)) say('G4, digits');
    if (/…/.test(text) && !['menu.apk', 'ksu.modAdd', 'keymap.replace', 'keymap.file', 'macroEditor.importFile', 'vendor.file', 'comp.file', 'archive.saveAs', 'archive.pick'].includes(id)) say('G5, no ellipsis but where a file is chosen next');
    if (/[\u4e00-\u9fff][,;:?()]/.test(text)) say('G, full-width punctuation');
    if (/^(act|st)\./.test(id) && [...text].length > 8) say('H1, too long for a button or a state');
  }
  return wrong;
}
