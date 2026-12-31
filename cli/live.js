// The live blocks (dataviewjs) of a note, run as Obsidian's Dataview would, in a hidden browser
// of their own (live.go): this is the part of Obsidian and Dataview they get. Nothing here
// reaches the internet, and the vault can only be written right after a tap on the tablet.
(() => {
'use strict';
const two = n => String(n).padStart(2, '0');
const post = (path, body) => fetch(path, { method: 'POST', body: JSON.stringify(body) });

// --- what Obsidian adds to the page's own objects ---
const make = (parent, tag, o, fn, ns) => {
  const e = ns ? document.createElementNS('http://www.w3.org/2000/svg', tag) : document.createElement(tag);
  if (typeof o === 'string') o = { cls: o };
  o = o || {};
  if (o.cls) { const c = Array.isArray(o.cls) ? o.cls.join(' ') : o.cls; e.setAttribute('class', c); }
  if (o.text != null) o.text instanceof Node ? e.append(o.text) : e.textContent = o.text;
  if (o.attr) for (const [k, v] of Object.entries(o.attr)) if (v != null && v !== false) e.setAttribute(k, v === true ? '' : v);
  for (const k of ['title', 'value', 'type', 'placeholder', 'href']) if (o[k] != null) k === 'value' ? e.value = o[k] : e.setAttribute(k, o[k]);
  if (parent) o.prepend ? parent.prepend(e) : parent.append(e);
  if (fn) fn(e);
  return e;
};
const add = (proto, fns) => { for (const [k, f] of Object.entries(fns)) if (!(k in proto)) Object.defineProperty(proto, k, { value: f, writable: true, configurable: true }); };
add(Node.prototype, {
  createEl(t, o, f) { return make(this, t, o, f); }, createDiv(o, f) { return make(this, 'div', o, f); }, createSpan(o, f) { return make(this, 'span', o, f); },
  createSvg(t, o, f) { return make(this, t, o, f, true); }, empty() { while (this.lastChild) this.lastChild.remove(); }, detach() { this.remove(); },
  appendText(s) { this.append(s); }, instanceOf(c) { return this instanceof c; },
});
add(Element.prototype, {
  setText(s) { s instanceof Node ? this.replaceChildren(s) : this.textContent = s; }, getText() { return this.textContent; },
  addClass(...c) { this.classList.add(...c); }, addClasses(c) { this.classList.add(...c); }, removeClass(...c) { this.classList.remove(...c); }, removeClasses(c) { this.classList.remove(...c); },
  toggleClass(c, on) { for (const x of [].concat(c)) this.classList.toggle(x, on); }, hasClass(c) { return this.classList.contains(c); },
  setAttr(k, v) { v == null ? this.removeAttribute(k) : this.setAttribute(k, v); }, setAttrs(o) { for (const k in o) this.setAttr(k, o[k]); }, getAttr(k) { return this.getAttribute(k); },
  find(s) { return this.querySelector(s); }, findAll(s) { return [...this.querySelectorAll(s)]; }, matchParent(s) { return this.closest(s); },
  setCssProps(o) { for (const k in o) this.style.setProperty(k, o[k]); }, setCssStyles(o) { Object.assign(this.style, o); },
  show() { this.style.display = ''; }, hide() { this.style.display = 'none'; }, toggle(on) { this.style.display = on ? '' : 'none'; }, isShown() { return !!this.offsetParent; },
  onClickEvent(f) { this.addEventListener('click', f); },
});
add(EventTarget.prototype, { on(t, s, f) { this.addEventListener(t, e => { const m = e.target.closest && e.target.closest(s); if (m) f.call(this, e, m); }); } });
add(Array.prototype, { contains(x) { return this.includes(x); }, first() { return this[0]; }, last() { return this[this.length - 1]; }, remove(x) { const i = this.indexOf(x); if (i >= 0) this.splice(i, 1); }, unique() { return [...new Set(this)]; } });
add(String.prototype, { contains(x) { return this.includes(x); } });
Object.assign(window, { createEl: (t, o, f) => make(null, t, o, f), createDiv: (o, f) => make(null, 'div', o, f), createSpan: (o, f) => make(null, 'span', o, f), createFragment: f => { const d = document.createDocumentFragment(); if (f) f(d); return d; }, activeDocument: document, activeWindow: window });

// --- the vault ---
const S = { files: new Map(), text: new Map(), pages: new Map(), dirs: [], daily: {}, note: '', busy: 0, wrote: false, open: '', web: '', says: [], blocks: new Map() };
const nameOf = p => p.slice(p.lastIndexOf('/') + 1);
const dirOf = p => p.includes('/') ? p.slice(0, p.lastIndexOf('/')) : '';
class TFolder { constructor(p) { this.path = p || '/'; this.name = nameOf(p); } get children() { return [...S.files.values()].filter(f => dirOf(f.path) === this.path); } }
class TFile {
  constructor(p, m, s) { this.path = p; this.name = nameOf(p); const i = this.name.lastIndexOf('.'); this.extension = i > 0 ? this.name.slice(i + 1) : ''; this.basename = i > 0 ? this.name.slice(0, i) : this.name; this.stat = { mtime: m, ctime: m, size: s }; }
  get parent() { return new TFolder(dirOf(this.path)); } get vault() { return app.vault; }
}
const scalar = v => {
  v = v.trim();
  if (/^(["']).*\1$/.test(v)) return v.slice(1, -1);
  if (/^\[.*\]$/.test(v) && !v.startsWith('[[')) return v.slice(1, -1).split(',').map(scalar).filter(x => x !== null && x !== '');
  if (/^-?\d+(\.\d+)?$/.test(v)) return Number(v);
  return v === 'true' ? true : v === 'false' ? false : v === '' || v === 'null' || v === '~' ? null : v;
};
const front = text => {
  const m = text.match(/^---\r?\n([\s\S]*?)\r?\n---(\r?\n|$)/);
  if (!m) return null;
  const o = {}; let key = '';
  for (const l of m[1].split(/\r?\n/)) {
    const it = l.match(/^\s*- (.*)$/), kv = l.match(/^([^\s:#][^:]*):(?:\s+(.*))?$/);
    if (it && key) (Array.isArray(o[key]) ? o[key] : o[key] = []).push(scalar(it[1]));
    else if (kv) o[key = kv[1].trim()] = scalar(kv[2] || '');
  }
  return o;
};
const linkRE = /!?\[\[([^\]|#]*)(#[^\]|]*)?(?:\\?\|([^\]]*))?\]\]/g;
class Link { constructor(path, display, sub) { this.path = path; this.display = display; this.subpath = sub; this.type = 'file'; this.embed = false; } toString() { return `[[${this.path}${this.subpath ? '#' + this.subpath : ''}|${this.display || nameOf(this.path).replace(/\.md$/, '')}]]`; } }
const links = s => [...s.matchAll(linkRE)].map(m => new Link((resolve(m[1]) || { path: m[1] }).path, m[3], (m[2] || '').slice(1)));
const parse = (path, text) => {
  const f = S.files.get(path), fm = front(text), lists = [], stack = [], heads = [];
  let code = false, section = null;
  text.split(/\r?\n/).forEach((l, n) => {
    const q = l.match(/^(?:\s*>)*\s?/)[0], body = l.slice(q.length), depth = (q.match(/>/g) || []).length;
    if (/^\s*(```|~~~)/.test(body)) { code = !code; return; }
    if (code) return;
    const h = body.match(/^(#{1,6})\s+(.*)$/);
    if (h) { heads.push({ heading: h[2], level: h[1].length }); section = h[2]; stack.length = 0; return; }
    const m = body.match(/^(\s*)([-*+]|\d+[.)])\s+(?:\[(.)\](?:\s+|$))?(.*)$/) || body.match(/^(\s*)([-*+])()$/);
    if (!m) { if (!body.trim()) return; if (!/^\s/.test(body)) stack.length = 0; return; }
    const pad = m[1].replace(/\t/g, '    ').length;
    while (stack.length && (stack[stack.length - 1].depth !== depth || stack[stack.length - 1].pad >= pad)) stack.pop();
    let t = m[4] || ''; const id = t.match(/\s*\^([A-Za-z0-9-]+)\s*$/);
    if (id) t = t.slice(0, id.index);
    const it = { text: t, symbol: m[2], line: n, lineCount: 1, path, task: m[3] !== undefined && m[3] !== '', children: [], link: new Link(path), section: new Link(path, null, section), header: section, blockId: id ? id[1] : undefined, outlinks: links(t), tags: t.match(/(?:^|\s)#[^\s#]+/g) || [] };
    if (it.task) { it.status = m[3]; it.checked = m[3] !== ' '; it.completed = /x/i.test(m[3]); it.subtasks = it.children; }
    Object.defineProperty(it, 'fullyCompleted', { get() { return !!it.completed && it.children.every(c => !c.task || c.fullyCompleted); } });
    for (const [, k, v] of t.matchAll(/[\[(]([\w -]+)::\s*([^\])]*)[\])]/g)) it[k] = scalar(v);
    if (stack.length) { stack[stack.length - 1].it.children.push(it); it.parent = stack[stack.length - 1].it.line; }
    stack.push({ depth, pad, it }); lists.push(it);
  });
  const day = f.basename.match(/^(\d{4})-(\d{2})-(\d{2})/), when = t => Object.assign(new Date(t), { toFormat: x => moment(t).format(x.replace(/y/g, 'Y').replace(/d/g, 'D')), toMillis: () => t });
  const tags = [...new Set([].concat((fm && fm.tags) || []).filter(Boolean).map(t => '#' + String(t).replace(/^#/, '')).concat(text.match(/(?:^|\s)#[A-Za-z][\w/-]*/g) || []).map(t => t.trim()))];
  const file = { path, name: f.basename, folder: dirOf(path), ext: f.extension, link: new Link(path), size: f.stat.size, mtime: when(f.stat.mtime), ctime: when(f.stat.ctime), tags: arr(tags), etags: arr(tags), aliases: arr([].concat((fm && fm.aliases) || [])), outlinks: arr(links(text)), frontmatter: fm || {}, lists: arr(lists), tasks: arr(lists.filter(i => i.task)), day: day ? when(+new Date(+day[1], day[2] - 1, +day[3])) : undefined };
  Object.defineProperty(file, 'inlinks', { get: () => arr([...S.text.keys()].filter(p => page(p).file.outlinks.array().some(l => l.path === path)).map(p => new Link(p))) });
  return Object.assign({}, fm || {}, { file, $heads: heads });
};
const resolve = link => {
  link = String(link || '').replace(/^\[\[|\]\]$/g, '').split(/[#|]/)[0].replace(/^\/|\/$/g, '').toLowerCase();
  if (!link) return null;
  let best = null;
  for (const f of S.files.values()) {
    const p = f.path.toLowerCase();
    if (p === link || p === link + '.md') return f;
    const n = nameOf(link);
    if ((f.name.toLowerCase() === n || f.name.toLowerCase() === n + '.md') && (!best || f.path.split('/').length < best.path.split('/').length)) best = f;
  }
  return best;
};
const page = p => {
  const f = S.files.has(p) ? S.files.get(p) : resolve(p instanceof Link ? p.path : p);
  if (!f || !S.text.has(f.path)) return undefined;
  if (!S.pages.has(f.path)) S.pages.set(f.path, parse(f.path, S.text.get(f.path)));
  return S.pages.get(f.path);
};
const read = async f => {
  const p = typeof f === 'string' ? f : f.path;
  if (S.text.has(p)) return S.text.get(p);
  S.busy++;
  try { const r = await fetch('/read?p=' + encodeURIComponent(p)); if (!r.ok) throw new Error('File not found: ' + p); return await r.text(); } finally { S.busy--; }
};
const write = async (p, text, fresh) => {
  if (fresh && S.files.has(p)) throw new Error('File already exists.');
  S.busy++;
  try {
    const r = await post('/write', { p, text, fresh: !!fresh });
    if (!r.ok) throw new Error(await r.text());
  } finally { S.busy--; }
  S.files.set(p, new TFile(p, Date.now(), text.length));
  if (/\.md$/i.test(p)) S.text.set(p, text);
  S.pages.clear(); S.wrote = true;
  return S.files.get(p);
};
const openIt = f => { const p = typeof f === 'string' ? f : f && f.path; if (p) S.open = p; };
const leaf = { openFile: async f => openIt(f), view: {}, setViewState: async s => openIt(s && s.state && s.state.file), rebuildView() {} };
const nothing = () => ({});
const app = window.app = {
  vault: {
    getName: () => S.name, getFiles: () => [...S.files.values()], getMarkdownFiles: () => [...S.files.values()].filter(f => f.extension === 'md'), getAllLoadedFiles: () => [...S.files.values(), ...S.dirs.map(d => new TFolder(d))],
    getAbstractFileByPath: p => S.files.get(p) || (S.dirs.includes(p) ? new TFolder(p) : null), getFileByPath: p => S.files.get(p) || null, getFolderByPath: p => S.dirs.includes(p) ? new TFolder(p) : null, getRoot: () => new TFolder(''),
    read, cachedRead: read, modify: (f, t) => write(f.path, t), create: (p, t) => write(p, t, true), process: async (f, fn) => { const t = fn(await read(f)); await write(f.path, t); return t; }, append: async (f, t) => write(f.path, await read(f) + t),
    createFolder: async p => { if (!S.dirs.includes(p)) S.dirs.push(p); }, on: nothing, offref() {}, configDir: '.obsidian', getResourcePath: f => '/read?p=' + encodeURIComponent(f.path),
    adapter: { read, write: (p, t) => write(p, t), exists: async p => S.files.has(p) || S.dirs.includes(p), mkdir: async p => { if (!S.dirs.includes(p)) S.dirs.push(p); }, list: async d => ({ files: [...S.files.keys()].filter(p => dirOf(p) === d), folders: S.dirs.filter(p => dirOf(p) === d) }), stat: async p => (S.files.get(p) || {}).stat || null, getResourcePath: p => '/read?p=' + encodeURIComponent(p), basePath: '' },
  },
  workspace: { getLeaf: () => leaf, activeLeaf: leaf, getMostRecentLeaf: () => leaf, iterateAllLeaves() {}, getActiveFile: () => S.files.get(S.note) || null, getActiveViewOfType: () => null, getLeavesOfType: () => [], openLinkText: async l => openIt(resolve(l) || l), on: nothing, offref() {}, trigger() {}, onLayoutReady: f => f() },
  metadataCache: { getFileCache: f => { const p = page(f.path); return p ? { frontmatter: Object.keys(p.file.frontmatter).length ? p.file.frontmatter : undefined, headings: p.$heads, tags: p.file.tags.array().map(tag => ({ tag })), listItems: p.file.lists.array() } : null; }, getCache: p => app.metadataCache.getFileCache({ path: p }), getFirstLinkpathDest: l => resolve(l), resolvedLinks: {}, on: nothing, offref() {} },
  fileManager: { processFrontMatter: async (f, fn) => {
    const text = await read(f), m = text.match(/^---\r?\n([\s\S]*?)\r?\n---(\r?\n|$)/), was = front(text) || {}, now = structuredClone(was); fn(now);
    const put = v => Array.isArray(v) ? '[' + v.map(put).join(', ') + ']' : typeof v === 'string' && (v === '' || /[:#\[\]{}"',&*]|^[\s\d-]|^(true|false|null)$/.test(v)) ? JSON.stringify(v) : v == null ? '' : String(v);
    let ls = m ? m[1].split(/\r?\n/) : [];
    for (const k of new Set([...Object.keys(was), ...Object.keys(now)])) {
      if (JSON.stringify(was[k]) === JSON.stringify(now[k])) continue;
      const i = ls.findIndex(l => l.startsWith(k + ':')); let n = i < 0 ? 0 : 1;
      while (i >= 0 && i + n < ls.length && /^(\s+\S|- )/.test(ls[i + n])) n++;
      const line = k in now ? [`${k}: ${put(now[k])}`] : [];
      i < 0 ? ls.push(...line) : ls.splice(i, n, ...line);
    }
    await write(f.path, `---\n${ls.join('\n')}\n---\n` + (m ? text.slice(m[0].length) : text));
  }, generateMarkdownLink: f => `[[${f.basename}]]` },
  commands: { executeCommandById: () => false, commands: {} }, openWithDefaultApp: () => { S.says.push('That file opens on the PC'); }, isMobile: true, loadLocalStorage: k => JSON.parse(localStorage.getItem(k)), saveLocalStorage: (k, v) => localStorage.setItem(k, JSON.stringify(v)),
  internalPlugins: { plugins: {}, getPluginById: id => id === 'daily-notes' ? { enabled: true, instance: { options: S.daily } } : null }, plugins: { plugins: {}, enabledPlugins: new Set(['dataview']), getPlugin: () => null },
};
class Notice { constructor(m) { S.says.push(m instanceof Node ? m.textContent : String(m)); } setMessage(m) { S.says.push(String(m)); } hide() {} }
window.Notice = Notice;
const obsidian = { Notice, TFile, TFolder, Platform: { isMobile: true, isDesktop: false, isDesktopApp: false, isMobileApp: true }, normalizePath: p => p.replace(/\/+/g, '/').replace(/^\/|\/$/g, ''), setIcon() {}, requestUrl: async () => { throw new Error('no internet from the tablet'); }, moment: (...a) => moment(...a), Component: class { registerInterval() {} } };
window.require = n => { if (n === 'obsidian') return obsidian; throw new Error('it needs Obsidian on the PC'); };
const NAMES = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December'], DAYS = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday'];
const moment = window.moment = x => { // only what's usual
  const d = x == null ? new Date() : x.toDate ? x.toDate() : new Date(typeof x === 'string' && /^\d{4}-\d{2}-\d{2}$/.test(x) ? x + 'T00:00' : x), step = (n, u, s) => { const e = new Date(d); u = String(u); /^d/.test(u) ? e.setDate(e.getDate() + s * n) : /^w/.test(u) ? e.setDate(e.getDate() + 7 * s * n) : /^(M|mo)/.test(u) ? e.setMonth(e.getMonth() + s * n) : /^y/.test(u) ? e.setFullYear(e.getFullYear() + s * n) : e.setTime(+e + s * n * (/^h/.test(u) ? 36e5 : 6e4)); return moment(e); };
  return { format: (f = 'YYYY-MM-DD') => f.replace(/\[([^\]]*)\]|YYYY|YY|MMMM|MMM|MM|M|DD|D|dddd|ddd|HH|H|mm|ss/g, (m, lit) => lit !== undefined ? lit : ({ YYYY: d.getFullYear(), YY: two(d.getFullYear() % 100), MMMM: NAMES[d.getMonth()], MMM: NAMES[d.getMonth()].slice(0, 3), MM: two(d.getMonth() + 1), M: d.getMonth() + 1, DD: two(d.getDate()), D: d.getDate(), dddd: DAYS[d.getDay()], ddd: DAYS[d.getDay()].slice(0, 3), HH: two(d.getHours()), H: d.getHours(), mm: two(d.getMinutes()), ss: two(d.getSeconds()) })[m]), toDate: () => d, valueOf: () => +d, add: (n, u) => step(n, u, 1), subtract: (n, u) => step(n, u, -1), diff: (o, u) => Math.trunc((+d - +moment(o).toDate()) / (/^d/.test(u || '') ? 864e5 : 1)), isValid: () => !isNaN(d), year: () => d.getFullYear(), month: () => d.getMonth(), date: () => d.getDate(), day: () => d.getDay() };
};

// --- Dataview's lists ---
const cmp = (a, b) => { if (a == null || b == null) return a == null ? (b == null ? 0 : -1) : 1; if (a instanceof Link) a = a.path; if (b instanceof Link) b = b.path; return typeof a === 'string' && typeof b === 'string' ? a.localeCompare(b) : a < b ? -1 : a > b ? 1 : 0; };
const isArr = x => x && x.$dv;
const flat = v => isArr(v) ? v.array() : Array.isArray(v) ? v : v == null ? [] : [v];
const listFns = a => ({
  array: () => a.slice(), values: a, where: f => arr(a.filter(f)), filter: f => arr(a.filter(f)), map: f => arr(a.map(f)), flatMap: f => arr(a.flatMap((x, i) => flat(f(x, i)))), mutate: f => { a.forEach(f); return arr(a); },
  limit: n => arr(a.slice(0, n)), slice: (i, j) => arr(a.slice(i, j)), concat: b => arr(a.concat(flat(b))), indexOf: (x, i) => a.indexOf(x, i), find: f => a.find(f), findIndex: f => a.findIndex(f), includes: x => a.includes(x), contains: x => a.includes(x), join: s => a.join(s ?? ', '),
  sort: (k = x => x, d = 'asc', c = cmp) => arr(a.slice().sort((x, y) => (String(d).toLowerCase().startsWith('desc') ? -1 : 1) * c(k(x), k(y)))), groupBy: (k, c = cmp) => { const m = new Map(); for (const x of a) { const v = k(x), id = String(v); m.has(id) ? m.get(id).rows.push(x) : m.set(id, { key: v, rows: [x] }); } return arr([...m.values()].map(g => ({ key: g.key, rows: arr(g.rows) })).sort((x, y) => c(x.key, y.key))); },
  distinct: (k = x => x) => { const s = new Set(); return arr(a.filter(x => { const v = String(k(x)); return !s.has(v) && s.add(v); })); }, every: f => a.every(f), some: f => a.some(f), none: f => !a.some(f), first: () => a[0], last: () => a[a.length - 1], forEach: f => a.forEach(f), reduce: (f, i) => a.reduce(f, i),
  sum: () => a.reduce((x, y) => x + y, 0), avg: () => a.length ? a.reduce((x, y) => x + y, 0) / a.length : 0, min: () => a.reduce((x, y) => cmp(x, y) <= 0 ? x : y), max: () => a.reduce((x, y) => cmp(x, y) >= 0 ? x : y),
  to: k => arr(a.flatMap(x => x == null ? [] : flat(x[k]))), into: k => arr(a.map(x => x[k])), expand: k => { const out = [], go = xs => { for (const x of flat(xs)) { out.push(x); go(x[k]); } }; go(a); return arr(out); },
});
const arr = x => {
  if (isArr(x)) return x;
  const a = Array.isArray(x) ? x : [...x], f = listFns(a);
  return new Proxy(f, { get: (t, k) => k === '$dv' ? true : k === 'length' ? a.length : k === Symbol.iterator ? a[Symbol.iterator].bind(a) : k === 'toJSON' ? () => a : typeof k === 'symbol' ? a[k] : /^\d+$/.test(k) ? a[k] : k in t ? t[k] : t.to(k) });
};

// --- a little Markdown, for what the blocks write as text ---
const esc = s => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
const inline = s => esc(s).replace(/`([^`]+)`/g, '<code>$1</code>').replace(/!?\[\[([^\]|]+)(?:\\?\|([^\]]*))?\]\]/g, (_, l, t) => `<a class="internal-link" data-href="${l}" href="#">${t || nameOf(l)}</a>`)
  .replace(/\[([^\]]+)\]\((https?:[^)\s]+)\)/g, '<a class="external-link" href="$2">$1</a>').replace(/\*\*(.+?)\*\*/g, '<strong>$1</strong>').replace(/(^|[^\w*])[*_]([^*_]+)[*_](?!\w)/g, '$1<em>$2</em>').replace(/~~(.+?)~~/g, '<del>$1</del>').replace(/==(.+?)==/g, '<mark>$1</mark>').replace(/\\([$*_#])/g, '$1').replace(/\n/g, '<br>');
const show = v => v == null ? '-' : v instanceof Date ? moment(v).format('MMMM DD, YYYY') : isArr(v) || Array.isArray(v) ? flat(v).map(show).join(', ') : typeof v === 'object' && !(v instanceof Link) ? JSON.stringify(v) : String(v);
const fill = (e, v) => { if (v instanceof Node) e.append(v); else if (isArr(v) || Array.isArray(v)) { const u = make(e, 'ul'); for (const x of flat(v)) fill(make(u, 'li'), x); } else e.innerHTML = inline(show(v)); return e; };

const tick = async t => {
  const f = S.files.get(t.path), ls = (await read(f)).split('\n'), l = ls[t.line] || '', m = l.match(/^((?:\s*>)*\s*(?:[-*+]|\d+[.)])\s+\[)(.)(\].*)$/s);
  if (!m || !m[3].includes(t.text.slice(0, 40))) throw new Error('that line changed');
  ls[t.line] = m[1] + (m[2] === ' ' ? 'x' : ' ') + m[3];
  await write(f.path, ls.join('\n'));
};
const taskItems = (ul, ts) => {
  for (const t of ts) {
    const li = make(ul, 'li', { cls: t.task ? 'dataview task-list-item' + (t.checked ? ' is-checked' : '') : 'dataview', attr: t.task ? { 'data-task': t.status } : {} });
    if (t.task) { const b = make(li, 'input', { cls: 'dataview task-list-item-checkbox', type: 'checkbox' }); b.checked = t.checked; b.onclick = e => { e.stopPropagation(); tick(t).then(again).catch(x => { S.says.push("Couldn't tick it: " + x.message); again(); }); }; }
    const s = make(li, 'span'); s.innerHTML = inline(t.text);
    if (t.children.length) taskItems(make(li, 'ul', 'contains-task-list'), t.children);
  }
};
const views = new Map();
const AsyncFunction = (async () => {}).constructor;
const dvFor = (root, comp) => {
  const el = (tag, v, o = {}) => fill(make(root, tag, { cls: o.cls, attr: o.attr }), v === '' ? document.createTextNode('') : v);
  const dv = {
    app, container: root, component: comp, currentFilePath: S.note, el, header: (n, t, o) => el('h' + n, t, o), paragraph: (t, o) => el('p', t, o), span: (t, o) => el('span', t, o),
    current: () => page(S.note), page: p => page(p), array: arr, isArray: x => isArr(x) || Array.isArray(x), compare: cmp, equal: (a, b) => cmp(a, b) === 0, clone: x => structuredClone(x), fileLink: (p, e, d) => new Link(p, d), sectionLink: (p, s, e, d) => new Link(p, d, s), date: x => x === 'today' ? moment(moment().format()).toDate() : new Date(String(x)), parse: scalar,
    pagePaths: src => dv.pages(src).file.path,
    pages: src => {
      let ps = [...S.text.keys()].map(page);
      if (src) for (const part of String(src).split(/\s+and\s+/i)) {
        const no = /^[-!]/.test(part), q = part.replace(/^[-!(]+|\)+$/g, '').trim(), or = q.split(/\s+or\s+/i).map(s => s.trim());
        ps = ps.filter(p => no !== or.some(s => s.startsWith('#') ? p.file.tags.array().some(t => t === s || t.startsWith(s + '/')) : /^".*"$/.test(s) ? (p.file.path + '/').startsWith(s.slice(1, -1).replace(/\/$/, '') + '/') || p.file.path === s.slice(1, -1) + '.md' : /^\[\[/.test(s) ? p.file.outlinks.array().some(l => l.path === (resolve(s) || {}).path) : true));
      }
      return arr(ps);
    },
    list: v => { const u = make(root, 'ul', 'dataview list-view-ul'); for (const x of flat(v)) fill(make(u, 'li'), x); },
    table: (h, rows) => { const t = make(root, 'table', 'dataview table-view-table'), tr = make(make(t, 'thead'), 'tr'), b = make(t, 'tbody'); for (const x of flat(h)) fill(make(tr, 'th'), x); for (const r of flat(rows)) { const e = make(b, 'tr'); for (const x of flat(r)) fill(make(e, 'td'), x); } },
    taskList: (ts, group = true) => {
      const all = flat(ts), inside = new Set(all.flatMap(t => t.children)), top = all.filter(t => !inside.has(t));
      if (!group) return taskItems(make(root, 'ul', 'contains-task-list'), top);
      for (const p of new Set(top.map(t => t.path))) { fill(make(root, 'h4'), new Link(p)); taskItems(make(root, 'ul', 'contains-task-list'), top.filter(t => t.path === p)); }
    },
    execute: () => { throw new Error('Dataview queries show on the PC'); }, query: async () => ({ successful: false, error: 'only on the PC' }), tryQuery: () => { throw new Error('Dataview queries show on the PC'); },
    io: { load: async p => read((resolve(p) || { path: p }).path), normalize: p => (resolve(p) || { path: p }).path, csv: async p => arr((await read(p)).trim().split(/\r?\n/).map(l => l.split(',')).reduce((o, r, i) => { if (!i) o.h = r; else o.push(Object.fromEntries(o.h.map((k, j) => [k, scalar(r[j] || '')]))); return o; }, [])) },
    view: async (path, input) => {
      let code = views.get(path);
      if (code == null) {
        try { code = await read(path + '.js'); } catch (e) { code = await read(path + '/view.js'); try { make(root, 'style', { text: await read(path + '/view.css') }); } catch (e) { /* none */ } }
        views.set(path, code);
      }
      return new AsyncFunction('dv', 'input', code).call(comp, dv, input);
    },
  };
  return dv;
};

// --- the blocks, for the tablet ---
const wait = ms => new Promise(r => setTimeout(r, ms));
const run = async b => {
  b.off.forEach(f => f()); b.off = []; b.root.replaceChildren(); b.err = ''; b.root.removeAttribute('style'); b.root.className = 'block-language-dataviewjs';
  const comp = { registerInterval: id => { b.off.push(() => clearInterval(id)); return id; }, registerEvent() {}, registerDomEvent: (e, t, f) => { e.addEventListener(t, f); b.off.push(() => e.removeEventListener(t, f)); }, register: f => b.off.push(f), addChild: x => x, load() {}, unload() {}, containerEl: b.root };
  try { await Promise.race([new AsyncFunction('dv', 'component', b.code).call({ container: b.root, component: comp, app }, dvFor(b.root, comp), comp), wait(15000).then(() => { throw new Error('it takes too long'); })]); }
  catch (e) { b.err = String(e && e.message || e); console.error(e); make(b.root, 'div', { cls: 'live-err', text: 'This block stopped: ' + b.err }); }
};
let running = null;
const again = async () => { for (const b of S.blocks.values()) await run(b); };
const settled = async (b, most) => { // drawn, and not growing any more
  let h = -1, same = 0;
  for (const t0 = Date.now(); Date.now() - t0 < most && same < 3;) {
    await wait(60);
    const n = b.root.getBoundingClientRect().height + S.busy / 1000;
    same = n === h && !S.busy ? same + 1 : 0; h = n;
  }
  for (const e of b.root.querySelectorAll('*')) { // whole, instead of scrolling inside
    const c = getComputedStyle(e);
    if (/auto|scroll/.test(c.overflowY) && e.scrollHeight > e.clientHeight + 2 && !/^(TEXTAREA|SELECT)$/.test(e.tagName)) { e.style.setProperty('max-height', 'none', 'important'); e.style.setProperty('height', 'auto', 'important'); e.style.setProperty('overflow', 'visible', 'important'); }
  }
  await new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)));
};
const shot = b => {
  window.scrollTo(0, 0);
  const r = b.root.getBoundingClientRect(), out = { x: r.x + scrollX, y: r.y + scrollY, w: r.width, h: b.root.childNodes.length ? Math.min(b.root.scrollHeight, 1700) : 0, err: b.err, open: S.open, web: S.web, say: S.says.join('\n'), wrote: S.wrote };
  if (r.height < 2 || !b.root.innerText.trim() && !b.root.querySelector('svg,canvas,img,input,button,progress')) out.h = 0;
  S.open = S.web = ''; S.says = []; S.wrote = false;
  return out;
};
let queue = Promise.resolve();
const inTurn = f => queue = queue.then(f, f);
window.live = {
  boot: async note => {
    const j = await (await fetch('/boot')).json();
    S.note = note; S.name = j.name; S.daily = j.daily || {}; S.dirs = j.dirs || [];
    for (const f of j.files) { S.files.set(f.p, new TFile(f.p, f.m, f.s)); }
    for (const [p, t] of Object.entries(j.text)) S.text.set(p, t);
    const cls = [].concat((front(S.text.get(note) || '') || {}).cssclasses || (front(S.text.get(note) || '') || {}).cssclass || []);
    document.getElementById('note').className = 'markdown-preview-view markdown-rendered ' + cls.join(' ');
    return true;
  },
  block: (key, code, w, inside) => inTurn(async () => {
    let b = S.blocks.get(key);
    if (!b) {
      const slot = make(document.getElementById('note'), 'div', { cls: 'live-slot' }); slot.style.width = w + 'px';
      let at = slot;
      for (const k of inside || []) { const [type, meta] = k.split('|'); at = make(make(at, 'div', { cls: 'callout live-in', attr: { 'data-callout': type, 'data-callout-metadata': meta || '' } }), 'div', 'callout-content live-in'); }
      b = { root: make(at, 'div'), code, off: [], err: '' };
      S.blocks.set(key, b);
      await run(b); await settled(b, 4000);
    } else await settled(b, 400);
    return shot(b);
  }),
  // what's at x, y of a block: a link to follow, or something only the tablet can ask for
  at: (key, x, y) => {
    const b = S.blocks.get(key); if (!b) return { gone: true };
    window.scrollTo(0, 0); window.scrollTo(0, b.root.getBoundingClientRect().y - 20);
    const r = b.root.getBoundingClientRect(), px = r.x + x, py = r.y + y, e = document.elementFromPoint(px, py);
    b.hit = e;
    if (!e) return { x: px, y: py };
    const a = e.closest('a');
    if (a && a.matches('.internal-link') && !a.onclick) return { open: a.getAttribute('data-href') };
    if (a && /^https?:/.test(a.getAttribute('href') || '')) return { web: a.href };
    const s = e.closest('select'); if (s) { b.hit = s; return { options: [...s.options].map(o => o.text), on: s.selectedIndex }; }
    const i = e.closest('input,textarea');
    if (i && !/^(checkbox|radio|button|submit|range|color)$/.test(i.type)) { b.hit = i; const l = i.labels && i.labels[0]; return { ask: (l && l.innerText || i.placeholder || i.title || 'Value').trim().slice(0, 60), value: i.value }; }
    return { x: px, y: py };
  },
  put: (key, v) => {
    const b = S.blocks.get(key), e = b && b.hit; if (!e) return false;
    if (e.tagName === 'SELECT') e.selectedIndex = v; else { e.focus(); e.value = v; }
    e.dispatchEvent(new Event('input', { bubbles: true })); e.dispatchEvent(new Event('change', { bubbles: true }));
    e.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true })); e.blur && e.blur();
    return true;
  },
  after: key => inTurn(async () => { const b = S.blocks.get(key); await wait(120); await settled(b, 2500); return shot(b); }),
  styles: kinds => { // a callout's colour and icon, as the vault's CSS has them
    const out = {}, note = document.getElementById('note');
    for (const k of kinds) {
      const [type, meta] = k.split('|'), e = make(note, 'div', { cls: 'callout', attr: { 'data-callout': type, 'data-callout-metadata': meta || '' } }), c = getComputedStyle(e);
      out[k] = { c: c.getPropertyValue('--callout-color').trim(), i: c.getPropertyValue('--callout-icon').trim().replace(/^lucide-/, '') };
      e.remove();
    }
    return out;
  },
};
document.addEventListener('click', e => { const a = e.target.closest && e.target.closest('a'); if (a) { e.preventDefault(); if (a.matches('.internal-link') && !e.defaultPreventedByView) S.open = S.open || a.getAttribute('data-href') || ''; } });
})();
