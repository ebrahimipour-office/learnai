// CR-73: one IIFE, so msg and t are not page globals.
(() => {
// T19.5d: UI strings come from the catalog the layout embeds as JSON (CSP allows no inline script).
// CR-73: a missing or bad catalog must not stop the listeners below; t() then shows the key.
let msg = {};
try { msg = JSON.parse(document.getElementById("i18n")?.textContent || "{}"); } catch {}
const t = (key) => msg[key] ?? key;

// T24.10: a server user without a stored time zone gets the browser's; the server never replaces a stored one.
const askZone = document.querySelector("body[data-ask-zone]");
if (askZone) {
  const timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  if (timezone) fetch("/settings/timezone", {
    method: "POST",
    headers: JSON.parse(askZone.getAttribute("hx-headers")),
    body: new URLSearchParams({ timezone, auto: "1" }),
  }).catch(() => {}); // the next page tries again
}
const zones = document.getElementById("timezones");
if (zones) for (const z of Intl.supportedValuesOf?.("timeZone") ?? []) zones.append(new Option("", z));

// Copy buttons (T4.5, CR-47, T9.11): CSP forbids inline handlers, so one delegated listener.
// data-copy buttons copy their path; .copy-code buttons copy the code block right after them.
// T10.11: print buttons share this listener. T10.14: so does open/close-all for topic groups.
document.addEventListener("click", async (ev) => {
  const risky = ev.target.closest("button[data-confirm]"); // CR-149
  if (risky && !confirm(risky.dataset.confirm)) return ev.preventDefault();
  if (ev.target.closest("button[data-print]")) return window.print();
  if (ev.target.closest("button[data-toggle-groups]")) {
    const all = [...document.querySelectorAll("#topic-results > .roadmap > details, #topic-results details[data-group]")]; // roadmap cards (T15.1) and groups, not the date form
    const open = all.some((d) => !d.open);
    // CR-64: close only the cards, so closedGroups keeps the groups the user left open
    const targets = open ? all : document.querySelectorAll("#topic-results > .roadmap > details");
    for (const d of targets) d.open = open; // each fires "toggle", which saves it
    return;
  }
  const btn = ev.target.closest("button[data-copy], button.copy-code");
  if (!btn) return;
  const code = btn.dataset.copy === undefined ? btn.nextElementSibling?.querySelector("code") : null;
  btn.dataset.label ??= btn.textContent;
  clearTimeout(btn._copyTimeout);
  try {
    await navigator.clipboard.writeText(code ? code.textContent : btn.dataset.copy);
    btn.textContent = t("js.copied");
  } catch {
    // clipboard blocked: select the text so Ctrl+C works
    if (code) getSelection().selectAllChildren(code);
    else btn.parentElement?.querySelector("input")?.select();
    btn.textContent = "Ctrl+C";
  }
  btn._copyTimeout = setTimeout(() => {
    btn.textContent = btn.dataset.label;
  }, 1500);
});

// T9.11: a copy button before each rendered code block, on load and after htmx swaps.
function addCodeButtons(root) {
  for (const wide of root.querySelectorAll(".viz .stage:has(svg.wide), .viz .cells")) wide.tabIndex = 0; // scrolls, also from the keyboard
  for (const pre of root.querySelectorAll(".md pre")) {
    pre.tabIndex = 0; // CR-153: a wide block scrolls, also from the keyboard
    if (pre.previousElementSibling?.classList.contains("copy-code")) continue;
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "copy-code";
    btn.textContent = t("js.copy");
    btn.setAttribute("aria-label", t("js.copy_code"));
    pre.before(btn);
  }
}
// T10.16: a topic opened from a search (?q=) marks the matches in its text and scrolls to the first.
// Text nodes only, never innerHTML; runs before the copy buttons so their labels are never marked.
// fold mirrors the server's search folding (roadmap.Normalize: Arabic ي/ى/ك, Persian and Arabic digits)
// with one-for-one replacements, so offsets in the folded text are offsets in the original (T12.1).
const fold = (s) =>
  s
    .toLowerCase()
    .replace(/[يى]/g, "ی")
    .replace(/ك/g, "ک")
    .replace(/[۰-۹٠-٩]/g, (d) => String(d.charCodeAt(0) % 16));
function highlight(root, q) {
  q = q && fold(q.trim());
  if (!q) return null;
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  const hits = [];
  for (let n; (n = walker.nextNode()); ) if (!n.parentElement?.closest("svg") && fold(n.nodeValue).includes(q)) hits.push(n); // a <mark> inside SVG text is not drawn
  let first = null;
  for (let n of hits) {
    // shortcut: assumes toLowerCase keeps length (true for Persian and ASCII), rare Unicode may shift the mark
    for (let i; (i = fold(n.nodeValue).indexOf(q)) >= 0; ) {
      const hit = n.splitText(i);
      n = hit.splitText(q.length);
      const mark = document.createElement("mark");
      mark.textContent = hit.nodeValue;
      hit.replaceWith(mark);
      const closed = mark.closest("details"); // a picture's text (T27.2)
      if (closed) closed.open = true;
      first ??= mark;
    }
  }
  return first;
}
// T27.5: the steps of a picture, one at a time. Without JavaScript and on paper they stay a numbered list.
// Every step is in the list from the start and the CSS shows the current one, so the page does not jump.
function addPlayers(root) {
  for (const list of root.querySelectorAll(".viz .steps")) {
    if (list.classList.contains("one")) continue;
    const fig = list.closest(".viz"), stage = fig.querySelector(".stage");
    const steps = [...list.children], parts = [...fig.querySelectorAll("[data-id]")];
    const fa = (n) => n.toLocaleString(document.documentElement.lang);
    const button = (label, act) => {
      const b = document.createElement("button");
      b.type = "button";
      b.textContent = label;
      b.addEventListener("click", act);
      return b;
    };
    let at = 0, timer = 0;
    const show = (i) => {
      at = Math.min(Math.max(i, 0), steps.length - 1);
      steps.forEach((s, k) => s.classList.toggle("now", k === at));
      const ids = steps[at].dataset.show.split(" ");
      const on = parts.filter((p) => p.classList.toggle("on", ids.includes(p.dataset.id))).map((p) => p.getBoundingClientRect());
      const box = stage.getBoundingClientRect(); // a wide picture scrolls to the step, inside its own frame
      if (on.length) stage.scrollLeft += (Math.min(...on.map((r) => r.left)) + Math.max(...on.map((r) => r.right)) - box.left - box.right) / 2;
      count.textContent = t("js.step.count").replace("%s", fa(at + 1)).replace("%s", fa(steps.length));
      prev.setAttribute("aria-disabled", at === 0); // not disabled: that would drop the keyboard focus
      next.setAttribute("aria-disabled", at === steps.length - 1);
    };
    const stop = () => {
      clearTimeout(timer);
      timer = 0;
      play.textContent = t("js.step.play");
    };
    const wait = () => { // long enough to read the step
      timer = setTimeout(() => {
        show(at + 1);
        if (at < steps.length - 1) wait();
        else stop();
      }, 1500 + 60 * (steps[at].querySelector(".say") ?? steps[at]).textContent.length);
    };
    const prev = button(t("js.step.prev"), () => { stop(); show(at - 1); });
    const next = button(t("js.step.next"), () => { stop(); show(at + 1); });
    const play = button(t("js.step.play"), () => {
      if (timer) return stop();
      if (at === steps.length - 1) show(0);
      play.textContent = t("js.step.stop");
      wait();
    });
    const count = document.createElement("span");
    const bar = document.createElement("div");
    bar.className = "player";
    bar.append(prev, play, next, count);
    if (steps.length < 2) play.hidden = true;
    list.before(bar);
    list.classList.add("one");
    list.setAttribute("aria-live", "polite");
    document.addEventListener("visibilitychange", () => { if (document.hidden && timer) stop(); });
    show(steps.findIndex((s) => s.querySelector("mark"))); // the step a search found, else the first
  }
}
// T27.9: a chart with sliders. The server checked the formulas and drew the start; these functions do the same as
// internal/viz/expr.go and explore.go, and a test compares them. No eval: the CSP forbids it, and a formula is AI text.
const finite = (v) => (Number.isFinite(v) ? v : NaN);
const functions = {
  log2: [1, Math.log2], ln: [1, Math.log], sqrt: [1, Math.sqrt], exp: [1, Math.exp], abs: [1, Math.abs],
  floor: [1, Math.floor], ceil: [1, Math.ceil], min: [2, Math.min], max: [2, Math.max],
};
function formula(src, names) { // gives a function of { name: value }, NaN where it has no finite value
  const tokens = src.match(/\d+(?:\.\d+)?(?:[eE][+-]?\d+)?|[a-z][a-z0-9_]*|\S/g) ?? [];
  let depth = 0;
  const fail = () => { throw new Error("formula: " + src); };
  const next = (...want) => (want.includes(tokens[0]) ? tokens.shift() : "");
  const call = (f, ...args) => (env) => {
    const a = args.map((g) => g(env));
    return a.some(Number.isNaN) ? NaN : finite(f(...a));
  };
  const ops = { "+": (a, b) => a + b, "-": (a, b) => a - b, "*": (a, b) => a * b, "/": (a, b) => a / b };
  const sum = () => {
    let e = product();
    for (let op; (op = next("+", "-")); ) e = call(ops[op], e, product());
    return e;
  };
  const product = () => {
    let e = unary();
    for (let op; (op = next("*", "/")); ) e = call(ops[op], e, unary());
    return e;
  };
  const unary = () => {
    if (++depth > 32) fail();
    let e;
    if (next("-")) e = call((v) => -v, unary());
    else {
      e = primary();
      if (next("^")) e = call(Math.pow, e, unary());
    }
    depth--;
    return e;
  };
  const primary = () => {
    if (next("(")) {
      const e = sum();
      if (!next(")")) fail();
      return e;
    }
    const tok = tokens.shift() ?? fail();
    if (/^\d/.test(tok)) {
      const v = Number(tok);
      return Number.isFinite(v) ? () => v : fail();
    }
    if (names.includes(tok)) return (env) => env[tok];
    if (!Object.hasOwn(functions, tok) || !next("(")) fail();
    const [count, f] = functions[tok], args = [sum()];
    while (args.length < count) args.push(next(",") ? sum() : fail());
    if (!next(")")) fail();
    return call(f, ...args);
  };
  const e = sum();
  return tokens.length ? fail() : e;
}
function number(v, digits, persian) {
  const fixed = (a, decimals) => {
    const s = Math.floor(a * 10 ** decimals + 0.5).toFixed(0).padStart(decimals + 1, "0");
    const frac = s.slice(s.length - decimals).replace(/0+$/, "");
    return s.slice(0, s.length - decimals).replace(/\B(?=(\d{3})+$)/g, ",") + (decimals && frac ? "." + frac : "");
  };
  const a = Math.abs(v);
  let power = 0, s;
  for (let m = a; m >= 10; m /= 10) power++;
  for (let m = a; m > 0 && m < 1; m *= 10) power--;
  if (a > 0 && (power >= 6 || power < -3)) {
    let m = a;
    for (let i = 0; i < power; i++) m /= 10;
    for (let i = 0; i < -power; i++) m *= 10;
    s = fixed(m, digits - 1);
    if (s === "10") { s = "1"; power++; }
    s += "×10^" + String(power).replace("-", "−");
  } else s = fixed(a, Math.max(0, digits - 1 - power));
  if (v < 0 && s !== "0") s = "−" + s;
  return persian ? s.replace(/\d/g, (d) => String.fromCharCode(0x6f0 + +d)).replace(/,/g, "\u066c").replace(".", "\u066b") : s;
}
function nice(v) {
  if (v < 1e-12) return [1, 0.2];
  let p = 1;
  while (p * 10 <= v) p *= 10;
  while (p > v) p /= 10;
  v *= 1 - 1e-9;
  if (v <= p) return [p, p / 5];
  if (v <= 2 * p) return [2 * p, p / 2];
  if (v <= 5 * p) return [5 * p, p];
  return [10 * p, 2 * p];
}
const px = (v) => String(Math.floor(v * 10 + 0.5) / 10);
const LEFT = 64, RIGHT = 308, TOP = 12, BOTTOM = 200, PIECES = 100, TAG_GAP = 14, MAX_NUMBER = 1e15;
function plot(curves, x, env, persian) {
  const ys = curves.map((f) => Array.from({ length: PIECES + 1 }, (_, i) => {
    const v = f({ ...env, [x.name]: x.min + ((x.max - x.min) * i) / PIECES });
    return Math.abs(v) <= MAX_NUMBER ? v : NaN; // a gap
  }));
  const known = ys.flat().filter((v) => !Number.isNaN(v));
  const lo = Math.min(0, ...known), hi = Math.max(0, ...known);
  const [top, step] = nice(Math.max(hi, -lo));
  let from = -Math.ceil(-lo / step - 1e-9), to = Math.ceil(hi / step - 1e-9);
  const rows = Math.floor(top / step + 0.5);
  if (hi >= -lo) to = rows;
  else from = -rows;
  const y = (v) => BOTTOM - ((BOTTOM - TOP) * (v / step - from)) / (to - from);
  const ticks = [];
  for (let t = from; t <= to; t++) ticks.push({ at: y(t * step), label: number(t * step, 3, persian) });
  const paths = ys.map((l) => l.map((v, i) => (Number.isNaN(v) ? "" : (i && !Number.isNaN(l[i - 1]) ? "L" : "M") + px(LEFT + ((RIGHT - LEFT) * i) / PIECES) + " " + px(y(v)))).join(""));
  const tags = ys.map((l) => y(l.findLast((v) => !Number.isNaN(v)) ?? 0));
  const order = tags.map((_, i) => i).sort((a, b) => tags[a] - tags[b]);
  for (let i = 1; i < order.length; i++) tags[order[i]] = Math.max(tags[order[i]], tags[order[i - 1]] + TAG_GAP);
  let floor = BOTTOM;
  for (const i of order.reverse()) {
    tags[i] = Math.min(tags[i], floor);
    floor = tags[i] - TAG_GAP;
  }
  return { paths, tags, ticks };
}
// Each control gets its slider here: without JavaScript there is only its value.
function addExplorers(root) {
  for (const box of root.querySelectorAll(".viz-explore .explore")) {
    if (box.querySelector("input")) continue;
    const svg = box.closest(".viz").querySelector("svg"), persian = box.dataset.persian === "true";
    const controls = [...box.querySelectorAll("[data-name]")].map((li) => {
      const [min, max, n, at] = ["min", "max", "n", "at"].map((k) => Number(li.dataset[k]));
      const input = document.createElement("input");
      // The positions 0 to n, not the values: the browser then never rounds a value. The larger end is on the right, as on the axis.
      Object.assign(input, { type: "range", min: 0, max: n, step: 1, value: at, dir: "ltr", autocomplete: "off" });
      input.setAttribute("aria-label", li.querySelector(".name").textContent);
      li.append(input);
      return { name: li.dataset.name, min, max, input, output: li.querySelector("output"),
        value: () => Number((min + ((max - min) * Number(input.value)) / n).toPrecision(12)) };
    });
    const x = controls.at(-1); // reads the curves, does not change them
    const cells = [...box.querySelectorAll("[data-expr]")];
    const curves = cells.map((c) => formula(c.dataset.expr, controls.map((s) => s.name)));
    const paths = svg.querySelectorAll(".curve"), tags = svg.querySelectorAll(".tag");
    const make = (tag, attrs) => {
      const e = document.createElementNS("http://www.w3.org/2000/svg", tag);
      for (const k in attrs) e.setAttribute(k, attrs[k]);
      return e;
    };
    const update = (moved) => {
      const env = {};
      for (const c of controls) {
        env[c.name] = c.value();
        c.output.textContent = number(env[c.name], 6, persian);
        c.input.setAttribute("aria-valuetext", c.output.textContent);
      }
      cells.forEach((c, i) => {
        const v = curves[i](env);
        c.textContent = Math.abs(v) <= MAX_NUMBER ? number(v, 3, persian) : "–";
      });
      const at = px(LEFT + ((RIGHT - LEFT) * (env[x.name] - x.min)) / (x.max - x.min));
      svg.querySelector(".guide").setAttribute("d", `M${at} ${TOP}V${BOTTOM}`);
      if (moved === x) return;
      const p = plot(curves, x, env, persian);
      p.paths.forEach((d, i) => paths[i].setAttribute("d", d));
      p.tags.forEach((y, i) => tags[i].setAttribute("y", px(y)));
      svg.querySelector(".ticks").replaceChildren(...p.ticks.flatMap((k) => {
        const text = make("text", { class: "y", x: LEFT - 6, y: px(k.at) });
        text.textContent = k.label;
        return [make("path", { d: `M${LEFT} ${px(k.at)}H${RIGHT}` }), text];
      }));
    };
    for (const c of controls) {
      c.input.addEventListener("input", () => update(c));
      c.input.setAttribute("aria-valuetext", c.output.textContent);
    }
  }
}
const articles = document.querySelectorAll("article.md");
if (articles.length) {
  const q = new URLSearchParams(location.search).get("q");
  let first = null;
  for (const a of articles) first = highlight(a, q) || first;
  addExplorers(document);
  addPlayers(document); // after the marks, before the scroll: it changes the height
  first?.scrollIntoView({ block: "center" });
}
addCodeButtons(document);

// T10.16: "/" search, "[" / "]" previous/next topic, "?" help. ev.code is the physical key, so it also works on a Persian layout.
document.addEventListener("keydown", (ev) => {
  if (ev.ctrlKey || ev.metaKey || ev.altKey || ev.target.closest?.("input, textarea, select, [contenteditable], dialog")) return;
  let act;
  if (ev.code === "Slash" && ev.shiftKey) act = () => document.getElementById("shortcuts")?.showModal();
  else if (ev.code === "Slash") {
    act = () => {
      const s = document.querySelector("input[type=search]");
      if (s) s.focus();
      else location.href = "/topics";
    };
  } else if (ev.code === "BracketLeft") act = () => document.querySelector('a[rel="prev"]')?.click();
  else if (ev.code === "BracketRight") act = () => document.querySelector('a[rel="next"]')?.click();
  if (!act) return;
  ev.preventDefault(); // keep "/" out of the field it focuses
  act();
});
// T22.23: Space shows the first hidden card answer, 1-4 grade the open one. Held keys (ev.repeat) and a second press
// after the form was submitted do nothing; typing in a field and focused buttons/links/summaries keep their own keys.
document.addEventListener("keydown", (ev) => {
  if (ev.ctrlKey || ev.metaKey || ev.altKey || ev.shiftKey || ev.target.closest?.("input, textarea, select, button, a, summary, [contenteditable], dialog")) return;
  const digit = /^(?:Digit|Numpad)([1-4])$/.exec(ev.code);
  if (ev.code === "Space") {
    const d = document.querySelector(".card-item details:not([open]):has(form.grade)");
    if (!d) return;
    ev.preventDefault();
    d.open = true;
  } else if (digit) {
    const f = document.querySelector(".card-item details[open] form.grade");
    if (!f) return;
    ev.preventDefault();
    if (ev.repeat || f.dataset.sent) return;
    f.dataset.sent = "1";
    f.querySelector(`button[value="${digit[1]}"]`)?.click();
  }
});
// T10.14: topic groups the user closed stay closed; T15.1: roadmap cards the user opened stay open
// (per browser; storage may be blocked).
function storedSet(key) {
  try {
    return new Set(JSON.parse(localStorage.getItem(key)) || []);
  } catch {
    return new Set();
  }
}
// CR-84: while a search or status filter is active every group stays open, so no match is hidden,
// and group toggles are not saved, so clearing the search brings the stored choice back unchanged.
const filtering = () => !!document.querySelector("#topic-results[data-filtered]");
function restoreGroups(root) {
  const closed = filtering() ? new Set() : storedSet("closedGroups"), opened = storedSet("openRoadmaps");
  for (const d of root.querySelectorAll("details[data-group]")) if (closed.has(d.dataset.group)) d.open = false;
  for (const d of root.querySelectorAll("details[data-roadmap]")) if (opened.has(d.dataset.roadmap)) d.open = true;
}
restoreGroups(document);
// "toggle" does not bubble: listen in the capture phase.
document.addEventListener("toggle", (ev) => {
  const { group, roadmap } = ev.target.dataset ?? {};
  if (group && filtering()) return;
  const [key, id, add] = group ? ["closedGroups", group, !ev.target.open]
    : roadmap ? ["openRoadmaps", roadmap, ev.target.open] : [];
  if (!key) return;
  const set = storedSet(key);
  if (add) set.add(id);
  else set.delete(id);
  try {
    localStorage.setItem(key, JSON.stringify([...set]));
  } catch {}
}, true);
document.body.addEventListener("htmx:afterSwap", (ev) => {
  addCodeButtons(ev.detail.target.isConnected ? ev.detail.target : document); // outerHTML removed the target (T27.7)
  // The search swaps #topic-results outerHTML, so target is the removed node. A poll (CR-150) leaves the groups alone.
  if (ev.detail.target.id === "topic-results") restoreGroups(document);
});

// CR-20: htmx drops non-swapped errors silently; surface them, and reload on a stale CSRF token (server restart).
function htmxFailed(ev) {
  const xhr = ev.detail.xhr;
  if (xhr && xhr.status === 403 && xhr.getResponseHeader("X-CSRF-Stale")) {
    if (textFields(document).some(unsent)) return showFlash(t("js.unsent")); // CR-151: a reload would lose it
    location.reload();
    return;
  }
  if (xhr?.status === 401) return showFlash(t("js.signed_out"), "/login"); // a new tab, so the text stays here
  showFlash(xhr && xhr.status ? t("js.request_failed").replace("%d", xhr.status) : t("js.offline"));
}
// CR-151: fixed at the bottom of the window (app.css), so it is seen wherever the page is scrolled to.
function showFlash(text, href) {
  const flash = document.getElementById("flash");
  if (!flash || (!flash.hidden && flash.textContent === text)) return; // a poll repeats it: keep focus, announce once
  if (href) {
    const a = document.createElement("a");
    Object.assign(a, { href, target: "_blank", rel: "noopener", textContent: text });
    flash.replaceChildren(a);
  } else flash.textContent = text;
  flash.hidden = false;
  document.activeElement?.scrollIntoView({ block: "nearest" }); // not under the message
}
document.body.addEventListener("htmx:responseError", htmxFailed);
document.body.addEventListener("htmx:sendError", htmxFailed);
// hide a stale alert once a later request succeeds
document.body.addEventListener("htmx:afterRequest", (ev) => {
  if (ev.detail.successful) document.getElementById("flash")?.setAttribute("hidden", "");
});

// CR-76: a finished job reloads the page, which would lose unsent text. The poll says where it is
// (dirty = section ids, "page" outside one) and the server then sends a link instead of HX-Refresh;
// F-25: a lesson section is re-rendered alone unless its own text is unsent.
// data-unsaved: the server sent the typed text back after an error, so defaultValue already equals it.
const unsent = (f) => f.value !== f.defaultValue || !!f.closest("form[data-unsaved]");
const textFields = (root) => [...root.querySelectorAll("textarea, input[type=text], input:not([type])")];
document.body.addEventListener("htmx:configRequest", (ev) => {
  if (!ev.detail.path.includes("poll=1")) return;
  const dirty = textFields(document).filter(unsent).map((f) => f.closest("section[id]")?.id || "page");
  if (dirty.length) ev.detail.parameters.dirty = dirty.join(" ");
});
// Text the server accepted is no longer unsent. Not ev.detail.successful: htmx-config makes it true for 409/413/422.
document.body.addEventListener("htmx:afterRequest", (ev) => {
  const { elt, xhr } = ev.detail;
  if (elt.matches("form") && xhr.status >= 200 && xhr.status < 300) {
    elt.removeAttribute("data-unsaved");
    for (const f of textFields(elt)) f.defaultValue = f.value;
  }
});

// CR-145: the answer being written is also kept in sessionStorage: it survives the trip to /login in this tab
// and is gone when the tab closes, so it does not stay on a shared computer. Storage may be blocked.
const drafts = (fn) => { try { return fn(sessionStorage); } catch { return null; } };
const editor = document.querySelector("form[data-draft]");
let keepDraft, draftTimer;
if (editor) {
  const { content, base } = editor.elements, pageBase = base.value;
  const key = "draft:" + editor.dataset.draft, note = document.getElementById("draft-note");
  const errors = document.getElementById("syntax-errors"); // of the text the server sent, not of a restored draft (T26.1)
  keepDraft = () => drafts((s) => unsent(content) ? s.setItem(key, JSON.stringify({ text: content.value, base: base.value })) : s.removeItem(key));
  const draft = drafts((s) => JSON.parse(s.getItem(key)));
  if (draft && editor.dataset.unsaved === undefined && draft.text !== content.value) {
    content.value = draft.text;
    base.value = draft.base; // what this text started from, so a newer saved version is still a conflict (CR-146)
    note.hidden = false;
    if (errors) errors.hidden = true;
  } else keepDraft(); // equal: drops it; an error page: keeps its text with its base
  note.querySelector("button").addEventListener("click", () => {
    content.value = content.defaultValue;
    base.value = pageBase;
    note.hidden = true;
    if (errors) errors.hidden = false;
    keepDraft();
    content.focus();
  });
  errors?.addEventListener("click", (ev) => {
    const line = +ev.target.closest("[data-line]")?.dataset.line;
    if (!line) return;
    const lines = content.value.split("\n"), start = lines.slice(0, line - 1).join("\n").length + (line > 1 ? 1 : 0);
    content.setSelectionRange(start, start + (lines[line - 1] ?? "").length);
    content.scrollTop = content.scrollHeight * (line - 4) / lines.length; // no wrapping, so all lines are equally high
    content.focus({ preventScroll: true });
    const top = content.getBoundingClientRect().top + content.scrollHeight * line / lines.length - content.scrollTop;
    document.defaultView.scrollBy(0, top - document.defaultView.innerHeight / 2); // the box can be taller than a phone
  });
  // T26.3: delegated, because htmx replaces #versions. Only Save stores the text.
  document.addEventListener("click", (ev) => {
    if (!ev.target.closest("[data-put-version]")) return;
    putText(content, 0, content.value.length, document.querySelector("#versions pre code, #versions .plain").textContent);
    if (errors) errors.hidden = true;
  });
}
// Replaces start..end of a text box as if typed: Ctrl+Z undoes it and "input" keeps the draft.
function putText(box, start, end, text) {
  box.focus();
  box.setSelectionRange(start, end);
  if (document.execCommand(text ? "insertText" : "delete", false, text)) return;
  box.setRangeText(text, start, end, "end");
  box.dispatchEvent(new Event("input", { bubbles: true }));
}
// T26.2: Tab, Shift+Tab and Enter indent in a code answer. After Esc, Tab leaves the box as usual (WCAG 2.1.2).
let tabLeaves = false;
document.addEventListener("focusout", () => { tabLeaves = false; });
document.addEventListener("keydown", (ev) => {
  const box = ev.target, indent = box.dataset?.indent;
  if (!indent || ev.ctrlKey || ev.altKey || ev.metaKey || ev.isComposing || ev.key === "Shift") return;
  const leave = tabLeaves;
  tabLeaves = ev.key === "Escape";
  if (ev.key !== "Tab" || leave) return;
  ev.preventDefault();
  const { value, selectionStart: from, selectionEnd: to } = box;
  if (from === to && !ev.shiftKey) return putText(box, from, to, indent);
  const start = value.slice(0, from).lastIndexOf("\n") + 1; // of the line
  const last = to > from && value[to - 1] === "\n" ? to - 1 : to; // a selection up to the start of a line leaves that line out
  const old = value.slice(start, last) + value.slice(last).split("\n", 1)[0];
  const text = ev.shiftKey ? old.replace(/^(\t| {1,4})/gm, "") : old.replace(/^(?=.)/gm, indent);
  if (text === old) return;
  putText(box, start, start + old.length, text);
  const caret = Math.max(start, from - old.length + text.length);
  if (from === to) box.setSelectionRange(caret, caret);
  else box.setSelectionRange(start, start + text.length);
});
// After the browser's own new line, not instead of it: Chrome does not scroll to the caret after execCommand.
document.addEventListener("input", (ev) => {
  const box = ev.target, indent = box.dataset?.indent;
  if (!indent || ev.inputType !== "insertLineBreak") return;
  const at = box.selectionStart, line = box.value.slice(0, at - 1).split("\n").pop();
  const text = /^[ \t]*/.exec(line)[0] + (/[{([:]\s*$/.test(line) ? indent : "");
  if (text) putText(box, at, at, text);
});
const saved = document.querySelector("[data-saved]");
if (saved) drafts((s) => s.removeItem("draft:" + saved.dataset.saved));
// The page's own address, without ?saved= (its message is for once) or the address of a POST (CR-149).
const ownURL = document.querySelector("[data-url]")?.dataset.url;
if (ownURL && ownURL !== location.pathname + location.search) history.replaceState(null, "", ownURL);

let sending = null; // the form that is leaving the page with its text
document.addEventListener("submit", (ev) => {
  if (ev.defaultPrevented) return; // htmx sends it and the page stays
  sending = ev.target;
  if (sending === editor) keepDraft();
  if (sending.getAttribute("action") !== "/logout") return;
  clearTimeout(draftTimer);
  drafts((s) => { for (const k of Object.keys(s)) if (k.startsWith("draft:")) s.removeItem(k); });
});
document.addEventListener("input", (ev) => {
  sending = null; // still here: the submit was cancelled
  if (!editor || ev.target !== editor.elements.content) return;
  clearTimeout(draftTimer);
  draftTimer = setTimeout(keepDraft, 500);
});
document.defaultView?.addEventListener("beforeunload", (ev) => {
  if ([...document.querySelectorAll("textarea")].some((f) => unsent(f) && !sending?.contains(f))) ev.preventDefault();
});

// CR-46: Draft form: trigger htmx live update only when selection controls (rule select or checkboxes) change,
// not on text input blur/change which caused focus loss and raced merge buttons.
document.addEventListener("change", (ev) => {
  const form = ev.target.closest("#draft-form");
  if (!form) return;
  if (ev.target.matches("select, input[type='checkbox']")) {
    if (window.htmx) {
      htmx.trigger(form, "selection-change");
    } else {
      form.dispatchEvent(new CustomEvent("selection-change", { bubbles: true }));
    }
  }
});


// CR-152: on a phone the nav is one row that scrolls sideways; show the current link (scrolls the nav, not the page).
const here = document.querySelector("header nav a[aria-current]");
if (here) {
  const nav = here.closest("nav"), a = here.getBoundingClientRect(), n = nav.getBoundingClientRect();
  nav.scrollLeft += (a.left + a.right - n.left - n.right) / 2;
}

// T9.5: a long absolute path shows only "/home/…"; scroll each path field to its end so the file name is visible.
for (const input of document.querySelectorAll(".path input")) input.scrollLeft = input.scrollWidth;
})();
