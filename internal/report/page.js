"use strict";
const $ = id => document.getElementById(id), data = JSON.parse($("data").textContent);
const count = new Intl.NumberFormat("en"), PAGE = 4096;

// Names come from a machine an intruder may have had. They only ever go into the page as text, and characters that do
// not print, or that turn the text around them the other way, are spelled out.
const plain = s => String(s).replace(/[\p{C}\u2028\u2029]/gu, c => "\\u{" + c.codePointAt(0).toString(16) + "}");
const make = (tag, cls, ...inside) => {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  for (const x of inside) e.append(x instanceof Node ? x : plain(x));
  return e;
};
const numbers = text => {
  const s = atob(text), b = Uint8Array.from(s, c => c.charCodeAt(0));
  return new Uint32Array(b.buffer);
};
const many = (n, one, more = one + "s") => `${count.format(n)} ${n === 1 ? one : more}`;
const size = n => n >= 2 ** 30 ? `${+(n / 2 ** 30).toFixed(1)} GiB` : `${+(n / 2 ** 20).toFixed(1)} MiB`;
const clock = t => t ? t.slice(11, 19) : "";

for (const s of data.steps) {
  for (const p of [s.memory, ...s.disks]) { p.at = numbers(p.at); p.row = numbers(p.row); }
  for (const r of s.rows) if (r.left) { r.left.whole = numbers(r.left.whole); r.left.overwritten = numbers(r.left.overwritten); }
}
const title = r => r.kind === "process" ? `${r.name}/${r.pid}` : r.name;
const isQuiet = s => data.quiet[0] === s.from && data.quiet[1] === s.to;

// Colours are places in this list: a page takes the highest that fits.
const look = getComputedStyle(document.documentElement);
const colours = ["sheet", "usual", "news", "ember", "heat"].map(n => look.getPropertyValue("--" + n).trim());
const USUAL = 1, NEWS = 2, EMBER = 3, HEAT = 4;

let step = data.steps.findIndex(s => s.rows.some(r => !r.background) && !isQuiet(s));
if (step < 0) step = 0;
let picked = data.steps[step].rows.find(r => !r.background)?.key;

// The map: 512 pages, which is 2 MiB, to a line. A larger machine gets longer lines, and then more pages to a cell.
const pages = data.memory / PAGE, across = pages > 131072 ? 1024 : 512, cell = Math.max(1, Math.ceil(pages / (1024 * 512)));
const down = Math.ceil(pages / cell / across), scale = across === 512 ? 4 : 2;

function shade(s, places, paint) {
  places.at.forEach((at, i) => {
    const r = s.rows[places.row[i]];
    paint(at, r.key === picked ? HEAT : r.background ? USUAL : NEWS);
  });
}

function drawMemory() {
  const s = data.steps[step], tone = new Uint8Array(across * down);
  const paint = (at, c) => { const i = Math.floor(at / cell); if (tone[i] < c) tone[i] = c; };
  shade(s, s.memory, paint);
  const l = s.rows.find(r => r.key === picked)?.left;
  if (l) { l.overwritten.forEach(at => paint(at, EMBER)); l.whole.forEach(at => paint(at, HEAT)); }
  const c = $("memory"), g = c.getContext("2d");
  c.width = across * scale; c.height = down * scale;
  tone.forEach((t, i) => {
    if (!t) return;
    g.fillStyle = colours[t];
    g.fillRect(i % across * scale, Math.floor(i / across) * scale, scale, scale);
  });
  c.setAttribute("aria-label", `Map of ${size(data.memory)} of memory: ${many(s.pages, "page")} changed from ${s.from} to ${s.to}. The list has the same as text.`);
}

function drawDisks() {
  const s = data.steps[step];
  $("disks").replaceChildren(...data.disks.map((d, n) => {
    const places = s.disks[n], width = 2048, tone = new Uint8Array(width), total = d.size / PAGE;
    shade(s, places, (at, c) => { const i = Math.floor(at / total * width); if (tone[i] < c) tone[i] = c; });
    const c = make("canvas"), g = c.getContext("2d");
    c.width = width; c.height = 36;
    // What stands out is drawn wide enough to be seen: a disk has far more blocks than a screen has dots.
    for (const t of [USUAL, NEWS, HEAT]) tone.forEach((x, i) => { if (x === t) { g.fillStyle = colours[t]; g.fillRect(i - (t > USUAL), 0, t > USUAL ? 4 : 2, 36); } });
    c.setAttribute("role", "img");
    c.setAttribute("aria-label", `${many(places.at.length, "block")} of disk ${d.name} changed`);
    return make("div", "", make("p", "", make("b", "", `Disk ${d.name}`), `, ${size(d.size)}${d.mount ? ", on " + d.mount : ""}. ${many(places.at.length, "block")} changed.`), c);
  }));
}

function drawKey() {
  const s = data.steps[step], r = s.rows.find(r => r.key === picked), items = [];
  const item = (cls, text) => items.push(make("li", "", make("i", "dot " + cls), text));
  if (r?.left?.had) {
    item("heat", `${title(r)} is gone, and its bytes are still here`);
    item("ember", "its pages, overwritten");
  } else if (r) item("heat", title(r));
  item("news", "changed, and stands out");
  item("usual", data.quiet.length ? "changed, as it does when nothing happens" : "changed, by the system itself");
  item("none", "did not change");
  $("key").replaceChildren(...items);
}

const groups = [
  ["Programs that began", r => r.kind === "process" && r.status === "new"],
  ["Programs that ended", r => r.kind === "process" && r.status === "ended"],
  ["Files that are new", r => r.kind === "file" && r.status === "new"],
  ["Files that are gone", r => r.kind === "file" && r.status === "removed"],
  ["Files with another name", r => r.kind === "file" && r.status === "renamed"],
  ["Programs that did more than they do when nothing happens", r => r.kind === "process"],
  ["Files that changed", r => r.kind === "file"],
  ["Memory nobody has any more", () => true],
];

function detail(r) {
  const out = make("dl"), say = (what, ...inside) => out.append(make("dt", "", what), make("dd", "", ...inside));
  if (r.kind === "process") {
    if (r.program) say("runs", r.program);
    if (r.command?.length) say("says it is", r.command.join(" "));
    if (r.parent) say("child of", String(r.parent));
  }
  for (const x of r.sockets || []) say("socket", x);
  const sections = Object.entries(r.sections || {}).sort((a, b) => b[1] - a[1]);
  if (sections.length) say("changed", sections.map(([k, n]) => `${count.format(n)} ${k}`).join(", "));
  if (r.executable) say("code", `${many(r.executable, "changed page")} can be run and belong to no file`);
  if (r.onlyInMemory) say("where", "only in memory, on no disk");
  if (r.holders?.length) say("open in", r.holders.join(", "));
  if (r.left?.had) {
    const l = r.left, taken = Object.values(l.taken || {}).reduce((a, b) => a + b, 0);
    say("had", `${many(l.had, "page")} of its own, ${size(l.had * PAGE)}`);
    say("still there", make("i", "dot heat"), `${many(l.whole.length, "page")}, every byte as it was`);
    say("overwritten", make("i", "dot ember"), many(l.overwritten.length, "page"));
    if (taken) say("in use again", many(taken, "page"));
  }
  for (const [who, n] of Object.entries(r.before || {})) say("were", `${count.format(n)} of ${who}`);
  if (r.usual) say("in quiet", `${count.format(r.usual)} pages and blocks between ${data.quiet.join(" and ")}`);
  return out.childElementCount ? out : null;
}

// named gives the title of a row, with the folders of a path held back, and places where a long one may break.
function named(r) {
  const text = plain(title(r)), cut = r.kind === "file" && text.startsWith("/") && !text.includes(" -> ") ? text.lastIndexOf("/", text.length - 2) + 1 : 0;
  const folders = make("span", "folders");
  for (const x of text.slice(0, cut).split(/(?<=\/)/)) folders.append(x, make("wbr"));
  return make("b", "", ...(cut ? [folders] : []), text.slice(cut));
}

function line(r) {
  const cellOf = n => make("span", n ? "" : "zero", count.format(n || 0));
  const b = make("button", "row" + (r.background ? " usual-row" : ""), named(r), cellOf(r.pages), cellOf(r.blocks));
  b.type = "button";
  b.setAttribute("aria-expanded", String(r.key === picked));
  b.onclick = () => { picked = r.key === picked ? undefined : r.key; draw(); };
  const more = r.key === picked && detail(r);
  return more ? [b, more] : [b];
}

let open = false;
function drawList() {
  const s = data.steps[step], out = [], news = s.rows.filter(r => !r.background), usual = s.rows.filter(r => r.background);
  for (const why of s.unnamed || []) out.push(make("p", "notice", `Without names: ${why}`));
  const head = make("div", "row head", make("span"), make("span", "", "pages"), make("span", "", "blocks"));
  if (news.length) out.push(head);
  else out.push(make("p", "notice", isQuiet(s) ? "Nothing special happened here. What changed is the measure for all the rest." : "Nothing but what always changes."));
  const left = new Set(news);
  for (const [name, fits] of groups) {
    const rows = [...left].filter(fits);
    if (!rows.length) continue;
    out.push(make("h2", "", name));
    for (const r of rows) { left.delete(r); out.push(...line(r)); }
  }
  if (usual.length) {
    const d = make("details", "", make("summary", "", data.quiet.length ? `Background: ${many(usual.length, "more line")}, no busier than when nothing happens` : `${many(usual.length, "more line")}, of the system itself`));
    d.open = open || !news.length;
    d.ontoggle = () => { if (news.length) open = d.open; };
    for (const r of usual) d.append(...line(r));
    out.push(d);
  }
  $("list").replaceChildren(...out);
}

function drawTime() {
  const at = data.points.map(p => Date.parse(p.captured)), first = at[0], span = at.at(-1) - first, even = !(span > 0) || at.some(Number.isNaN);
  // To scale, but no interval so narrow that it cannot be read.
  let widths = data.steps.map((_, i) => even ? 1 : Math.max((at[i + 1] - at[i]) / span, 0.12));
  const sum = widths.reduce((a, b) => a + b, 0);
  widths = widths.map(w => w / sum * 100);
  let left = 0;
  const out = [], lefts = [0];
  data.steps.forEach((s, i) => {
    const b = make("button", "", make("em", "", `${s.from} to ${s.to}`), make("strong", "", many(s.pages, "page")), make("span", "", `${many(s.blocks, "block")}${isQuiet(s) ? ", a quiet stretch" : ""}`));
    b.type = "button"; b.style.left = `calc(${left}% + 1px)`; b.style.width = `calc(${widths[i]}% - 1px)`;
    b.setAttribute("aria-pressed", String(i === step));
    b.setAttribute("aria-label", `${s.from} to ${s.to}: ${many(s.pages, "page")} and ${many(s.blocks, "block")} changed`);
    b.onclick = () => go(i);
    out.push(b);
    lefts.push(left += widths[i]);
  });
  data.points.forEach((p, i) => {
    const m = make("div", "moment" + (i === data.points.length - 1 ? " last" : ""), make("b", "", p.label), make("span", "", clock(p.captured)));
    m.style.left = `${lefts[i]}%`;
    out.push(m);
  });
  $("time").replaceChildren(...out);
}

function go(i) {
  if (i < 0 || i >= data.steps.length) return;
  step = i;
  const rows = data.steps[step].rows;
  if (!rows.some(r => r.key === picked)) picked = rows.find(r => !r.background)?.key;
  draw();
}

function draw() { drawTime(); drawMemory(); drawDisks(); drawKey(); drawList(); }

function tip(e) {
  const c = $("memory"), box = c.getBoundingClientRect(), s = data.steps[step], t = $("tip");
  const x = Math.floor((e.clientX - box.left) / box.width * across), y = Math.floor((e.clientY - box.top) / box.height * down);
  let best = -1, far = 3 * 3 + 1;
  s.memory.at.forEach((at, i) => {
    const n = Math.floor(at / cell), d = (n % across - x) ** 2 + (Math.floor(n / across) - y) ** 2;
    if (d < far) { far = d; best = i; }
  });
  let text, at;
  if (best >= 0) { at = s.memory.at[best]; text = title(s.rows[s.memory.row[best]]); }
  const r = s.rows.find(r => r.key === picked), here = (y * across + x) * cell;
  if (r?.left?.whole.includes(here)) { at = here; text = `${title(r)} had this, and its bytes are still here`; }
  t.hidden = text === undefined;
  if (t.hidden) return;
  t.replaceChildren(plain(text), make("small", "", `page ${count.format(at)}, ${size(at * PAGE)} into memory`));
  const sheet = $("sheet").getBoundingClientRect(), left = e.clientX - sheet.left;
  t.style.left = left > sheet.width / 2 ? "auto" : `${left + 14}px`;
  t.style.right = left > sheet.width / 2 ? `${sheet.width - left + 14}px` : "auto";
  t.style.top = `${e.clientY - sheet.top + 14}px`;
}

const [id, ...rest] = data.machine.split(" "), name = rest.join(" ") || id;
document.title = plain(`${name}: what changed`);
$("title").append(plain(`What changed in ${name}`));
$("why").append(plain(data.why));
for (const [k, v] of [["machine", id], ["memory", size(data.memory)], ["sealed", data.sealed.replace("T", " ").replace(/\.\d+/, "").replace("Z", " UTC")], ["seal", data.seal.slice(0, 32)], ["", data.seal.slice(32)]])
  $("facts").append(make("dt", "", k), make("dd", /^[0-9a-f]{32}$/.test(v) ? "hash" : "", v));
for (let i = 0; i < 8; i++) {
  const tick = make("span", "", i ? String(data.memory / 2 ** 20 * i / 8) : "MiB");
  tick.style.top = `${i * 12.5}%`;
  $("scale").append(tick);
}
$("foot").append(
  make("p", "", `One dot is ${many(cell, "page")} of memory, 4 KiB each, in the place it has in the machine; one line is ${size(across * cell * PAGE)}. The arrow keys go from moment to moment.`),
  make("p", "", "The names were read from the machine's own kernel, and someone with root in the machine can make it lie. This page is a drawing and not the evidence. The evidence is the sealed folder:"),
  make("p", "", make("code", "", `warmscene verify FOLDER ${data.seal}`)));
$("memory").onmousemove = tip;
$("memory").onmouseleave = () => { $("tip").hidden = true; };
addEventListener("keydown", e => {
  if (e.altKey || e.ctrlKey || e.metaKey) return;
  if (e.key === "ArrowRight") go(step + 1);
  if (e.key === "ArrowLeft") go(step - 1);
});
draw();
