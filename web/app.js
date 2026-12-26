"use strict";

/* ============================================================
   Estoque — app web (PWA) para contagem de estoque
   ============================================================ */

const $ = (sel, el = document) => el.querySelector(sel);
const $$ = (sel, el = document) => [...el.querySelectorAll(sel)];
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const icon = (id, cls = "") => `<svg class="${cls}"><use href="#i-${id}"/></svg>`;
const fmt = new Intl.NumberFormat("pt-BR");
const n = (v) => fmt.format(v);

const store = {
  get(k, d) { try { const v = localStorage.getItem(k); return v === null ? d : JSON.parse(v); } catch { return d; } },
  set(k, v) { localStorage.setItem(k, JSON.stringify(v)); },
  del(k) { localStorage.removeItem(k); },
};

const state = {
  token: store.get("token", null),
  user: store.get("user", null),
  products: [],
  currentId: store.get("currentId", null),
  settings: Object.assign({ vibrate: true, keepAwake: false }, store.get("settings", {})),
  hist: Object.assign({ tab: "mov", period: "7d", from: "", to: "", product: "", group: "auto", at: "" }, store.get("histFilters", {})),
};

/* ---------------- API ---------------- */

async function api(method, path, body) {
  const res = await fetch("/api" + path, {
    method,
    headers: Object.assign({ "Content-Type": "application/json" }, state.token ? { Authorization: "Bearer " + state.token } : {}),
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  let data = null;
  try { data = await res.json(); } catch { /* vazio */ }
  if (res.status === 401 && path !== "/auth/login") {
    logout();
    throw new Error((data && data.error) || "Sessão expirada");
  }
  if (res.status === 403 && data && /senha provisória/.test(data.error || "")) {
    if (state.user) state.user.must_change_password = true;
    showFirstPassword();
  }
  if (!res.ok) throw new Error((data && data.error) || "Erro " + res.status);
  return data;
}

/* ---------------- UI helpers ---------------- */

let toastTimer;
function toast(msg, err = false) {
  const t = $("#toast");
  t.textContent = msg;
  t.classList.toggle("err", err);
  t.classList.add("show");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.remove("show"), 2600);
}

function haptic() {
  if (state.settings.vibrate && navigator.vibrate) navigator.vibrate(12);
}

/** Abre o modal. `onSubmit(action, formData)` pode retornar false para manter aberto. */
function openModal(html, onSubmit) {
  const dlg = $("#modal");
  const form = $("#modal-form");
  form.innerHTML = html;
  const handler = async (e) => {
    e.preventDefault();
    const action = e.submitter ? e.submitter.value : "ok";
    if (action === "cancel") { close(); return; }
    const btns = $$("button", form);
    btns.forEach((b) => (b.disabled = true));
    try {
      const keep = onSubmit ? await onSubmit(action, new FormData(form)) : true;
      if (keep !== false) close();
    } catch (err) {
      toast(err.message, true);
    } finally {
      btns.forEach((b) => (b.disabled = false));
    }
  };
  function close() {
    form.removeEventListener("submit", handler);
    dlg.close();
  }
  form.addEventListener("submit", handler);
  dlg.addEventListener("click", (e) => { if (e.target === dlg) close(); }, { once: true });
  dlg.showModal();
  const first = $("input:not([type=radio]):not([type=hidden])", form);
  if (first && matchMedia("(min-width: 900px)").matches) first.focus();
  return { close, form };
}

function confirmModal(title, text, okLabel = "Confirmar", danger = false) {
  return new Promise((resolve) => {
    let done = false;
    openModal(`
      <h2>${esc(title)}</h2>
      <p class="muted">${esc(text)}</p>
      <div class="modal-actions">
        <button class="btn" value="cancel">Cancelar</button>
        <button class="btn ${danger ? "danger" : "primary"}" value="ok">${esc(okLabel)}</button>
      </div>`, () => { done = true; resolve(true); });
    $("#modal").addEventListener("close", () => { if (!done) resolve(false); }, { once: true });
  });
}

/* ---------------- Auth ---------------- */

function showLogin() {
  $("#app-view").classList.add("hidden");
  $("#login-view").classList.remove("hidden");
  $("#login-form").classList.remove("hidden");
  $("#first-pwd-form").classList.add("hidden");
}

// Primeiro acesso ou senha redefinida pelo admin: obriga a criar uma senha própria.
function showFirstPassword(prefill = "") {
  $("#app-view").classList.add("hidden");
  $("#login-view").classList.remove("hidden");
  $("#login-form").classList.add("hidden");
  const f = $("#first-pwd-form");
  f.reset();
  f.username.value = state.user ? state.user.username : "";
  f.current.value = prefill;
  f.current.closest("label").classList.toggle("hidden", !!prefill);
  $("#first-pwd-name").textContent = state.user ? (state.user.name || state.user.username) : "";
  f.classList.remove("hidden");
  (prefill ? f.new : f.current).focus();
}

$("#first-pwd-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const f = e.target;
  const err = $("#first-pwd-error");
  err.classList.add("hidden");
  const fail = (m) => { err.textContent = m; err.classList.remove("hidden"); };
  if (f.new.value !== f.confirm.value) return fail("As senhas novas não são iguais.");
  if (f.new.value.length < 8) return fail("A nova senha precisa ter pelo menos 8 caracteres.");
  const btn = $("button[type=submit]", f);
  btn.disabled = true;
  try {
    const u = await api("PUT", "/me/password", { current: f.current.value, new: f.new.value });
    state.user = u;
    store.set("user", u);
    f.reset();
    toast("Senha criada");
    await startApp();
  } catch (ex) {
    fail(ex.message);
  } finally {
    btn.disabled = false;
  }
});

$("#first-pwd-cancel").addEventListener("click", logout);

function logout() {
  state.token = null;
  state.user = null;
  store.del("token");
  store.del("user");
  showLogin();
}

$("#login-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const fd = new FormData(e.target);
  const err = $("#login-error");
  err.classList.add("hidden");
  const btn = $("button[type=submit]", e.target);
  btn.disabled = true;
  try {
    const r = await api("POST", "/auth/login", { username: fd.get("username"), password: fd.get("password") });
    state.token = r.token;
    state.user = r.user;
    store.set("token", r.token);
    store.set("user", r.user);
    const typed = fd.get("password");
    e.target.reset();
    if (r.user.must_change_password) showFirstPassword(typed);
    else await startApp();
  } catch (ex) {
    err.textContent = ex.message;
    err.classList.remove("hidden");
  } finally {
    btn.disabled = false;
  }
});

/* ---------------- Produtos ---------------- */

async function loadProducts() {
  try {
    state.products = await api("GET", "/products");
    state.loadError = null;
  } catch (e) {
    state.loadError = e.message;
    throw e;
  }
  if (!state.products.find((p) => p.id === state.currentId)) {
    state.currentId = state.products[0] ? state.products[0].id : null;
    store.set("currentId", state.currentId);
  }
}

const productById = (id) => state.products.find((p) => p.id === id);
const isLow = (p) => p.min_alert !== null && p.min_alert !== undefined && p.quantity <= p.min_alert;

// Cada produto tem uma fila de requisições: toques rápidos ficam em ordem e a tela responde na hora.
const queues = new Map();
const pending = new Map();

function move(id, kind, amount = 0, note = "") {
  const p = productById(id);
  if (!p) return;
  const qty = amount || p.step;
  let optimistic = p.quantity;
  if (kind === "in") optimistic += qty;
  else if (kind === "out") optimistic -= qty;
  else if (kind === "set") optimistic = amount;
  else if (kind === "reset") optimistic = 0;
  if (optimistic < 0) { toast("Estoque não pode ficar negativo", true); return; }
  p.quantity = optimistic;
  haptic();
  renderCounts(id, true);

  pending.set(id, (pending.get(id) || 0) + 1);
  const prev = queues.get(id) || Promise.resolve();
  const next = prev.then(async () => {
    try {
      const updated = await api("POST", `/products/${id}/move`, { kind, amount, note });
      const left = pending.get(id) - 1;
      pending.set(id, left);
      if (left === 0) { Object.assign(p, updated); renderCounts(id); }
    } catch (err) {
      pending.set(id, pending.get(id) - 1);
      toast(err.message, true);
      await loadProducts();
      render();
    }
  });
  queues.set(id, next);
}

function updatedLine(p) {
  if (!p.updated_by) return "";
  const d = new Date(p.updated_at);
  const today = new Date().toDateString() === d.toDateString();
  return `Atualizado por ${esc(p.updated_by)} ${today ? "às" : "em " + dfShort.format(d) + " às"} ${dfTime.format(d)}`;
}

function renderCounts(id, bump = false) {
  const p = productById(id);
  if (!p) return;
  $$(`[data-count="${id}"]`).forEach((el) => {
    el.textContent = n(p.quantity);
    if (bump && el.classList.contains("big-number")) {
      el.classList.add("bump");
      setTimeout(() => el.classList.remove("bump"), 90);
    }
  });
  $$(`[data-low="${id}"]`).forEach((el) => el.classList.toggle("hidden", !isLow(p)));
  $$(`[data-upd="${id}"]`).forEach((el) => { el.innerHTML = updatedLine(p); });
  $$(`.counter-card[data-id="${id}"]`).forEach((el) => el.classList.toggle("low", isLow(p)));
}

function productForm(p) {
  const isNew = !p;
  p = p || { name: "", unit: "un", step: 1, min_alert: null };
  openModal(`
    <h2>${isNew ? "Novo produto" : "Editar produto"}</h2>
    <label>Nome<input name="name" required maxlength="60" value="${esc(p.name)}" placeholder="Ex.: Gelo 5kg"></label>
    <div class="modal-actions">
      <label>Unidade<input name="unit" maxlength="12" value="${esc(p.unit)}" placeholder="un, pct, kg"></label>
      <label>Qtd. por toque<input name="step" type="number" inputmode="numeric" min="1" value="${p.step}"></label>
    </div>
    <div class="modal-actions">
      <label>Alerta de estoque baixo<input name="min_alert" type="number" inputmode="numeric" min="0" value="${p.min_alert ?? ""}" placeholder="Opcional"></label>
      ${isNew ? `<label>Estoque inicial<input name="quantity" type="number" inputmode="numeric" min="0" value="0"></label>` : "<span></span>"}
    </div>
    <div class="modal-actions">
      <button class="btn" value="cancel">Cancelar</button>
      <button class="btn primary" value="save">${isNew ? "Cadastrar" : "Salvar"}</button>
    </div>
    ${isNew || !(state.user && state.user.is_admin) ? "" : `<button class="btn danger block" value="archive">Remover produto</button>`}
  `, async (action, fd) => {
    if (action === "archive") {
      const ok = await confirmModal("Remover produto?", `“${p.name}” sai da lista de todos. Nada é apagado: o histórico continua guardado e dá para restaurar em Opções → Produtos removidos.`, "Remover", true);
      if (!ok) return;
      await api("DELETE", `/products/${p.id}`);
      toast("Produto removido");
      await loadProducts();
      render();
      return;
    }
    const min = fd.get("min_alert");
    const body = {
      name: fd.get("name"),
      unit: fd.get("unit"),
      step: parseInt(fd.get("step"), 10) || 1,
    };
    if (min === "") { if (!isNew) body.clear_min_alert = true; } else body.min_alert = parseInt(min, 10);
    if (isNew) body.quantity = parseInt(fd.get("quantity"), 10) || 0;
    const saved = isNew ? await api("POST", "/products", body) : await api("PUT", `/products/${p.id}`, body);
    await loadProducts();
    if (isNew) { state.currentId = saved.id; store.set("currentId", saved.id); }
    toast(isNew ? "Produto cadastrado" : "Produto salvo");
    if (isNew && route() !== "todos") location.hash = "#/";
    render();
  });
}

function amountForm(p, kind = "in") {
  openModal(`
    <h2>${esc(p.name)}</h2>
    <div class="seg">
      <label><input type="radio" name="kind" value="in" ${kind === "in" ? "checked" : ""}><span>Entrada</span></label>
      <label><input type="radio" name="kind" value="out" ${kind === "out" ? "checked" : ""}><span>Saída</span></label>
    </div>
    <label>Quantidade (${esc(p.unit)})<input name="amount" type="number" inputmode="numeric" min="1" required placeholder="0"></label>
    <label>Observação<input name="note" maxlength="200" placeholder="Opcional, ex.: pedido do cliente X"></label>
    <div class="modal-actions">
      <button class="btn" value="cancel">Cancelar</button>
      <button class="btn primary" value="ok">Lançar</button>
    </div>`, (a, fd) => {
    const amount = parseInt(fd.get("amount"), 10);
    if (!amount || amount < 1) { toast("Informe a quantidade", true); return false; }
    move(p.id, fd.get("kind"), amount, fd.get("note") || "");
  });
}

function setForm(p) {
  openModal(`
    <h2>Ajustar contagem</h2>
    <p class="muted">Use depois de contar o estoque físico de “${esc(p.name)}”. Hoje: ${n(p.quantity)} ${esc(p.unit)}.</p>
    <label>Quantidade contada<input name="amount" type="number" inputmode="numeric" min="0" required value="${p.quantity}"></label>
    <label>Observação<input name="note" maxlength="200" placeholder="Opcional"></label>
    <div class="modal-actions">
      <button class="btn" value="cancel">Cancelar</button>
      <button class="btn primary" value="ok">Ajustar</button>
    </div>`, (a, fd) => {
    const v = parseInt(fd.get("amount"), 10);
    if (isNaN(v) || v < 0) { toast("Valor inválido", true); return false; }
    move(p.id, "set", v, fd.get("note") || "");
  });
}

async function moveProduct(p, dir) {
  const ids = state.products.map((x) => x.id);
  const i = ids.indexOf(p.id);
  const j = i + dir;
  if (j < 0 || j >= ids.length) return;
  [ids[i], ids[j]] = [ids[j], ids[i]];
  await api("POST", "/products/reorder", { ids });
  await loadProducts();
  render();
}

function productMenu(p) {
  const idx = state.products.indexOf(p);
  openModal(`
    <h2>${esc(p.name)}</h2>
    <div class="menu-list">
      <button class="item" value="amount">${icon("list")}<span class="grow">Lançar quantidade</span></button>
      <button class="item" value="set">${icon("hash")}<span class="grow">Ajustar contagem</span></button>
      <button class="item" value="edit">${icon("edit")}<span class="grow">Editar produto</span></button>
      <button class="item" value="history">${icon("clock")}<span class="grow">Ver histórico</span></button>
      <button class="item" value="audit">${icon("edit")}<span class="grow">Ver alterações do cadastro</span></button>
      ${idx > 0 ? `<button class="item" value="left">${icon("chev", "flip")}<span class="grow">Mover para a esquerda</span></button>` : ""}
      ${idx < state.products.length - 1 ? `<button class="item" value="right">${icon("chev")}<span class="grow">Mover para a direita</span></button>` : ""}
    </div>
    <div class="modal-actions single"><button class="btn" value="cancel">Fechar</button></div>
  `, (action) => {
    setTimeout(() => {
      if (action === "amount") amountForm(p);
      if (action === "set") setForm(p);
      if (action === "edit") productForm(p);
      if (action === "left") moveProduct(p, -1).catch((e) => toast(e.message, true));
      if (action === "right") moveProduct(p, 1).catch((e) => toast(e.message, true));
      if (action === "history" || action === "audit") {
        Object.assign(state.hist, { product: String(p.id), tab: action === "audit" ? "audit" : "mov" });
        store.set("histFilters", state.hist);
        location.hash = "#/historico";
      }
    }, 0);
  });
}

/* ---------------- Telas ---------------- */

function route() {
  const h = location.hash.replace(/^#\/?/, "");
  return ["todos", "historico", "config"].includes(h) ? h : "home";
}

function render() {
  const r = route();
  $$(".view").forEach((v) => v.classList.remove("active"));
  $(`#view-${r}`).classList.add("active");
  $$(".sidenav a").forEach((a) => a.classList.toggle("active", a.dataset.route === r));
  if (r === "home") renderHome();
  if (r === "todos") renderTodos();
  if (r === "historico") renderHistory();
  if (r === "config") renderConfig();
}

function emptyState() {
  if (state.loadError) {
    return `<div class="empty">
    <p>Não foi possível carregar os produtos: ${esc(state.loadError)}</p>
    <button class="btn primary" data-action="reload">Tentar de novo</button>
  </div>`;
  }
  return `<div class="empty">
    <p>Nenhum produto cadastrado ainda.</p>
    <button class="btn primary" data-action="new-product">${icon("plus")} Cadastrar produto</button>
  </div>`;
}

function renderHome() {
  const el = $("#view-home");
  const p = productById(state.currentId);
  el.innerHTML = `
    <div class="tabs-bar">
      <div class="tabs" role="tablist">
        ${state.products.map((x) => `<button class="tab ${x.id === state.currentId ? "active" : ""}" data-tab="${x.id}" role="tab"><span>${esc(x.name)}</span></button>`).join("")}
      </div>
      <button class="icon-btn" data-action="new-product" aria-label="Novo produto">${icon("plus")}</button>
      <a class="icon-btn" href="#/todos" aria-label="Todos">${icon("list")}</a>
    </div>
    ${p ? `
    <div class="counter">
      <div class="counter-actions">
        <button class="icon-btn" data-act="reset" aria-label="Zerar">${icon("zero")}</button>
        <button class="icon-btn" data-act="edit" aria-label="Editar">${icon("edit")}</button>
        <button class="icon-btn" data-act="menu" aria-label="Mais opções">${icon("dots")}</button>
      </div>
      <div class="counter-main">
        <div class="big-number" data-count="${p.id}">${n(p.quantity)}</div>
        <div class="counter-sub">${esc(p.unit)}${p.step > 1 ? ` · ${p.step} por toque` : ""}</div>
        <div class="updated-by" data-upd="${p.id}">${updatedLine(p)}</div>
        <div class="low-badge ${isLow(p) ? "" : "hidden"}" data-low="${p.id}"><span>Estoque baixo · mín. ${p.min_alert ?? 0}</span></div>
      </div>
      <div class="counter-buttons">
        <button class="round minus" data-act="out" aria-label="Diminuir">${icon("minus")}</button>
        <button class="qty-btn" data-act="amount" aria-label="Lançar quantidade">${icon("list")}</button>
        <button class="round plus" data-act="in" aria-label="Aumentar">${icon("plus")}</button>
      </div>
    </div>` : emptyState()}
  `;
  const active = $(".tab.active", el);
  if (active) active.scrollIntoView({ inline: "nearest", block: "nearest" });
}

$("#view-home").addEventListener("click", async (e) => {
  const tab = e.target.closest("[data-tab]");
  if (tab) {
    state.currentId = Number(tab.dataset.tab);
    store.set("currentId", state.currentId);
    renderHome();
    return;
  }
  const b = e.target.closest("[data-act]");
  const p = productById(state.currentId);
  if (!b || !p) return;
  const act = b.dataset.act;
  if (act === "in" || act === "out") move(p.id, act);
  if (act === "amount") amountForm(p);
  if (act === "edit") productForm(p);
  if (act === "menu") productMenu(p);
  if (act === "reset") {
    if (await confirmModal("Zerar contagem?", `“${p.name}” vai para 0. Fica registrado no histórico.`, "Zerar", true)) move(p.id, "reset");
  }
});

// Deslizar para os lados troca de produto no celular
(() => {
  let x0 = null, y0 = null;
  const el = $("#view-home");
  el.addEventListener("touchstart", (e) => {
    if (e.target.closest(".tabs, button")) { x0 = null; return; }
    x0 = e.touches[0].clientX; y0 = e.touches[0].clientY;
  }, { passive: true });
  el.addEventListener("touchend", (e) => {
    if (x0 === null) return;
    const dx = e.changedTouches[0].clientX - x0, dy = e.changedTouches[0].clientY - y0;
    x0 = null;
    if (Math.abs(dx) < 60 || Math.abs(dy) > Math.abs(dx)) return;
    const i = state.products.findIndex((p) => p.id === state.currentId);
    const j = i + (dx < 0 ? 1 : -1);
    if (j >= 0 && j < state.products.length) {
      state.currentId = state.products[j].id;
      store.set("currentId", state.currentId);
      renderHome();
    }
  });
})();

function renderTodos() {
  const el = $("#view-todos");
  el.innerHTML = `
    <h1 class="page-title">Todos os produtos</h1>
    <div class="page-body">
      ${state.products.length ? `<div class="cards">
        ${state.products.map((p) => `
          <div class="card counter-card ${isLow(p) ? "low" : ""}" data-id="${p.id}">
            <span class="low-flag">Estoque baixo</span>
            <button class="mini" data-act="out" aria-label="Diminuir ${esc(p.name)}">${icon("minus")}</button>
            <div>
              <div class="num" data-count="${p.id}">${n(p.quantity)}</div>
              <button class="name" data-act="open">${esc(p.name)} ${icon("chev")}</button>
              <div class="tm-meta" data-upd="${p.id}">${updatedLine(p)}</div>
            </div>
            <button class="mini plus" data-act="in" aria-label="Aumentar ${esc(p.name)}">${icon("plus")}</button>
          </div>`).join("")}
      </div>` : emptyState()}
    </div>`;
}

$("#view-todos").addEventListener("click", (e) => {
  const b = e.target.closest("[data-act]");
  const card = e.target.closest("[data-id]");
  if (!b || !card) return;
  const id = Number(card.dataset.id);
  if (b.dataset.act === "open") {
    state.currentId = id;
    store.set("currentId", id);
    location.hash = "#/";
  } else move(id, b.dataset.act);
});

/* ---------------- Histórico ---------------- */

const ymd = (d) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;

function periodRange(h) {
  const today = new Date();
  const back = (days) => { const d = new Date(); d.setDate(d.getDate() - days); return d; };
  switch (h.period) {
    case "today": return [ymd(today), ymd(today)];
    case "yesterday": return [ymd(back(1)), ymd(back(1))];
    case "7d": return [ymd(back(6)), ymd(today)];
    case "30d": return [ymd(back(29)), ymd(today)];
    case "month": return [ymd(new Date(today.getFullYear(), today.getMonth(), 1)), ymd(today)];
    case "all": return ["", ""];
    default: return [h.from, h.to];
  }
}

const PERIODS = [["today", "Hoje"], ["yesterday", "Ontem"], ["7d", "7 dias"], ["30d", "30 dias"], ["month", "Este mês"], ["all", "Tudo"], ["custom", "Escolher datas"]];
const GROUPS = [["auto", "Automático"], ["hour", "Por hora"], ["day", "Por dia"], ["week", "Por semana"], ["month", "Por mês"], ["none", "Cada toque"]];

const dfDay = new Intl.DateTimeFormat("pt-BR", { weekday: "long", day: "2-digit", month: "long" });
const dfShort = new Intl.DateTimeFormat("pt-BR", { day: "2-digit", month: "2-digit" });
const dfWeekday = new Intl.DateTimeFormat("pt-BR", { weekday: "short" });
const dfTime = new Intl.DateTimeFormat("pt-BR", { hour: "2-digit", minute: "2-digit" });
const dfMonth = new Intl.DateTimeFormat("pt-BR", { month: "long", year: "numeric" });

function groupWhen(g, mode) {
  const s = new Date(g.start), e = new Date(g.end);
  const day = `${dfShort.format(s)} (${dfWeekday.format(s).replace(".", "")})`;
  switch (mode) {
    case "hour": { const h = s.getHours(); return `${String(h).padStart(2, "0")}h – ${String((h + 1) % 24).padStart(2, "0")}h`; }
    case "day": return day;
    case "week": { const end = new Date(s); end.setDate(end.getDate() + 6); return `${dfShort.format(s)} a ${dfShort.format(end)}`; }
    case "month": return dfMonth.format(s);
    default: {
      const a = dfTime.format(s), b = dfTime.format(e);
      return a === b ? a : `${a} – ${b}`;
    }
  }
}

function signed(v) { return (v > 0 ? "+" : v < 0 ? "−" : "") + n(Math.abs(v)); }

function groupLine(g) {
  const parts = [];
  if (g.in) parts.push(`<span class="c-in">▲ Entrada +${n(g.in)}</span>`);
  if (g.out) parts.push(`<span class="c-out">▼ Saída −${n(g.out)}</span>`);
  if (g.adjust || g.kinds.includes("set") || g.kinds.includes("reset")) {
    const label = g.kinds.includes("reset") && g.quantity_after === 0 && !g.in && !g.out ? "Zerado" : `Ajuste ${signed(g.adjust)}`;
    parts.push(`<span class="c-adj">${label}</span>`);
  }
  return parts.join(" · ");
}

function groupClass(g) {
  if (g.adjust && !g.in && !g.out) return "adj";
  return g.net >= 0 ? "in" : "out";
}

const HIST_TABS = [["mov", "Movimentos"], ["audit", "Alterações"], ["tm", "Máquina do tempo"]];

function localDateTimeValue(d = new Date()) {
  const p = (x) => String(x).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}T${p(d.getHours())}:${p(d.getMinutes())}`;
}

async function renderHistory() {
  const el = $("#view-historico");
  const h = state.hist;
  if (h.product && !productById(Number(h.product))) h.product = "";
  const tab = h.tab || "mov";
  const productSelect = `<label class="full">Produto
          <select name="product">
            <option value="">Todos os produtos</option>
            ${state.products.map((p) => `<option value="${p.id}" ${String(p.id) === h.product ? "selected" : ""}>${esc(p.name)}</option>`).join("")}
          </select>
        </label>`;
  let filters = "";
  if (tab === "tm") {
    filters = `
      <div class="filters">
        <label class="full">Ver o estoque como estava em
          <input type="datetime-local" name="at" value="${esc(h.at || localDateTimeValue())}" max="${localDateTimeValue()}">
        </label>
      </div>`;
  } else {
    filters = `
      <div class="chips full" role="group" aria-label="Período">
        ${PERIODS.map(([k, l]) => `<button class="chip ${h.period === k ? "active" : ""}" data-period="${k}"><span>${l}</span></button>`).join("")}
      </div>
      <div class="filters">
        ${productSelect}
        ${tab === "mov" ? `<label>Agrupar
          <select name="group">${GROUPS.map(([k, l]) => `<option value="${k}" ${h.group === k ? "selected" : ""}>${l}</option>`).join("")}</select>
        </label>` : ""}
        <label class="${h.period === "custom" ? "" : "hidden"}">De<input type="date" name="from" value="${esc(h.from)}"></label>
        <label class="${h.period === "custom" ? "" : "hidden"}">Até<input type="date" name="to" value="${esc(h.to)}"></label>
      </div>`;
  }
  el.innerHTML = `
    <h1 class="page-title">Histórico</h1>
    <div class="page-body">
      <div class="seg hist-tabs">
        ${HIST_TABS.map(([k, l]) => `<button class="${tab === k ? "on" : ""}" data-htab="${k}">${l}</button>`).join("")}
      </div>
      ${filters}
      <div id="hist-results"><p class="muted">Carregando…</p></div>
    </div>`;
  await loadHistory();
}

const FIELD_LABELS = { name: "Nome", unit: "Unidade", step: "Qtd. por toque", min_alert: "Alerta mínimo", archived: "Removido",
  quantity: "Quantidade", username: "Usuário", is_admin: "Administrador", active: "Ativo", must_change_password: "Senha provisória" };
const ACTION_LABELS = { create: "Criou", update: "Alterou", archive: "Removeu", restore: "Restaurou", deactivate: "Desativou",
  reactivate: "Reativou", password: "Trocou a senha de" };

function fmtVal(k, v) {
  if (v === null || v === undefined || v === "") return "—";
  if (typeof v === "boolean") return v ? "sim" : "não";
  return esc(String(v));
}

async function loadAudit(box) {
  const h = state.hist;
  const [from, to] = periodRange(h);
  const qs = new URLSearchParams();
  if (from) qs.set("from", from);
  if (to) qs.set("to", to);
  if (h.product) { qs.set("entity", "product"); qs.set("entity_id", h.product); }
  const list = await api("GET", "/audit?" + qs);
  if (!list.length) return `<div class="empty"><p>Nenhuma alteração de cadastro nesse período.</p></div>`;
  let lastDay = "";
  return `<ul class="timeline">${list.map((e) => {
    let d = dfDay.format(new Date(e.at)); d = d.charAt(0).toUpperCase() + d.slice(1);
    const head = d !== lastDay ? `<li class="day-head">${d}</li>` : "";
    lastDay = d;
    const what = e.entity === "product" ? "produto" : "usuário";
    const fields = e.action === "update" || e.action === "create"
      ? e.changed.filter((k) => FIELD_LABELS[k] && (e.action === "update" || k === "name" || k === "quantity"))
          .map((k) => `<div class="diff"><span>${FIELD_LABELS[k]}</span> ${e.action === "update" ? `<s>${fmtVal(k, e.before[k])}</s> → ` : ""}<b>${fmtVal(k, e.after[k])}</b></div>`).join("")
      : "";
    return `${head}<li class="tl-item ${e.action === "archive" || e.action === "deactivate" ? "out" : e.action === "create" || e.action === "restore" ? "in" : "adj"}">
      <div class="tl-head"><span class="when">${dfTime.format(new Date(e.at))}</span></div>
      <div class="tl-prod">${esc(e.user)}</div>
      <div class="tl-main">${ACTION_LABELS[e.action] || e.action} ${what} “${esc(e.entity_name || (e.after && (e.after.name || e.after.username)) || "#" + e.entity_id)}”</div>
      ${fields ? `<div class="diffs">${fields}</div>` : ""}
    </li>`;
  }).join("")}</ul>`;
}

async function loadTimeMachine(box) {
  const at = state.hist.at || localDateTimeValue();
  const data = await api("GET", "/snapshot?at=" + encodeURIComponent(new Date(at).toISOString()));
  const when = new Date(data.at);
  const list = data.products.filter((p) => !p.archived);
  const head = `<div class="section-label">Estoque em ${dfShort.format(when)} às ${dfTime.format(when)}</div>`;
  if (!list.length) return head + `<div class="empty"><p>Nenhum produto existia nesse momento.</p></div>`;
  return head + `<div class="cards">${list.map((p) => {
    const now = productById(p.id);
    const diff = now ? now.quantity - p.quantity : null;
    const low = p.min_alert !== null && p.quantity <= p.min_alert;
    return `<div class="card counter-card tm-card ${low ? "low" : ""}">
      <span class="low-flag">Estoque baixo</span>
      <span></span>
      <div>
        <div class="num">${n(p.quantity)}</div>
        <div class="name">${esc(p.name)} · ${esc(p.unit)}</div>
        <div class="tm-meta">${p.last_move_at ? `Última contagem ${dfShort.format(new Date(p.last_move_at))} ${dfTime.format(new Date(p.last_move_at))} por ${esc(p.last_move_by || "—")}` : "Sem movimentos até aqui"}</div>
        ${diff !== null && diff !== 0 ? `<div class="tm-meta">Hoje: ${n(now.quantity)} (${signed(diff)})</div>` : ""}
      </div>
      <span></span>
    </div>`;
  }).join("")}</div>
  <p class="group-hint">Nomes e alertas antigos aparecem como eram na data. Alterações de cadastro feitas antes desta função existir não têm versão anterior.</p>`;
}

let histSeq = 0;
async function loadHistory() {
  const box = $("#hist-results");
  if (!box) return;
  const tab = state.hist.tab || "mov";
  if (tab !== "mov") {
    const seq = ++histSeq;
    try {
      const html = tab === "audit" ? await loadAudit(box) : await loadTimeMachine(box);
      if (seq === histSeq) box.innerHTML = html;
    } catch (e) {
      box.innerHTML = `<p class="error">${esc(e.message)}</p>`;
    }
    return;
  }
  const h = state.hist;
  const [from, to] = periodRange(h);
  const qs = new URLSearchParams({ group: h.group });
  if (from) qs.set("from", from);
  if (to) qs.set("to", to);
  if (h.product) qs.set("products", h.product);
  const seq = ++histSeq;
  let data;
  try {
    data = await api("GET", "/history?" + qs);
  } catch (e) {
    box.innerHTML = `<p class="error">${esc(e.message)}</p>`;
    return;
  }
  if (seq !== histSeq) return;
  if (!data.groups.length) {
    box.innerHTML = `<div class="empty"><p>Nenhuma movimentação nesse período.</p></div>`;
    return;
  }
  const totals = data.totals.map((t) => `
    <div class="card total-card">
      <h3><span>${esc(t.product_name)}</span><span class="muted">${n(t.quantity_start)} → ${n(t.quantity_end)} ${esc(t.unit)}</span></h3>
      <div class="stats">
        <div class="stat">Entradas<b class="${t.in ? "c-in" : ""}">${t.in ? "+" + n(t.in) : "0"}</b></div>
        <div class="stat">Saídas<b class="${t.out ? "c-out" : ""}">${t.out ? "−" + n(t.out) : "0"}</b></div>
        ${t.adjust ? `<div class="stat">Ajustes<b class="c-adj">${signed(t.adjust)}</b></div>` : ""}
        <div class="stat">Saldo<b>${signed(t.net) || "0"}</b></div>
      </div>
    </div>`).join("");

  const byDay = data.group === "auto" || data.group === "none" || data.group === "hour";
  let lastDay = "";
  const items = data.groups.map((g) => {
    let head = "";
    if (byDay) {
      let d = dfDay.format(new Date(g.start));
      d = d.charAt(0).toUpperCase() + d.slice(1);
      if (d !== lastDay) { head = `<li class="day-head">${d}</li>`; lastDay = d; }
    }
    const meta = [];
    if (g.count > 1) meta.push(`${n(g.count)} lançamentos`);
    if (g.users.length) meta.push(esc(g.users.join(", ")));
    if (g.notes && g.notes.length) meta.push("“" + esc(g.notes.join("”, “")) + "”");
    return `${head}<li class="tl-item ${groupClass(g)}">
      <div class="tl-head"><span class="when">${groupWhen(g, data.group)}</span></div>
      <div class="tl-prod">${esc(g.product_name)}</div>
      <div class="tl-main">${groupLine(g)}</div>
      <div class="tl-qty">${n(g.quantity_before)} → ${n(g.quantity_after)} ${esc(g.unit)}</div>
      ${meta.length ? `<div class="tl-meta">${meta.map((m) => `<span>${m}</span>`).join("")}</div>` : ""}
    </li>`;
  }).join("");

  box.innerHTML = `
    <div class="section-label">Resumo do período</div>
    <div class="totals">${totals}</div>
    <div class="section-label">Movimentações</div>
    <ul class="timeline">${items}</ul>
    ${data.truncated ? `<p class="muted">Mostrando só as movimentações mais recentes. Reduza o período para ver tudo.</p>` : ""}`;
}

$("#view-historico").addEventListener("click", (e) => {
  const t = e.target.closest("[data-htab]");
  if (t) {
    state.hist.tab = t.dataset.htab;
    store.set("histFilters", state.hist);
    renderHistory();
    return;
  }
  const c = e.target.closest("[data-period]");
  if (!c) return;
  state.hist.period = c.dataset.period;
  if (c.dataset.period === "custom" && !state.hist.from) {
    const [f, t] = periodRange({ period: "7d" });
    state.hist.from = f; state.hist.to = t;
  }
  store.set("histFilters", state.hist);
  renderHistory();
});

$("#view-historico").addEventListener("change", (e) => {
  const name = e.target.name;
  if (!["product", "group", "from", "to", "at"].includes(name)) return;
  state.hist[name] = e.target.value;
  store.set("histFilters", state.hist);
  loadHistory();
});

/* ---------------- Configurações ---------------- */

let wakeLock = null;
async function applyWakeLock() {
  try {
    if (state.settings.keepAwake && "wakeLock" in navigator && document.visibilityState === "visible") {
      if (!wakeLock) {
        wakeLock = await navigator.wakeLock.request("screen");
        wakeLock.addEventListener("release", () => { wakeLock = null; });
      }
    } else if (wakeLock) {
      await wakeLock.release();
      wakeLock = null;
    }
  } catch { /* navegador sem suporte */ }
}
document.addEventListener("visibilitychange", applyWakeLock);

const isIOS = /iphone|ipad|ipod/i.test(navigator.userAgent);
const isStandalone = matchMedia("(display-mode: standalone)").matches || navigator.standalone === true;

async function renderConfig() {
  const el = $("#view-config");
  const u = state.user || {};
  el.innerHTML = `
    <h1 class="page-title">Opções</h1>
    <div class="page-body">
      <div class="group-label">Conta</div>
      <div class="group">
        <div class="item"><span class="grow">${esc(u.name || u.username)}</span><span class="value">${esc(u.username)}${u.is_admin ? ' <span class="tag">admin</span>' : ""}</span></div>
        <button class="item" data-cfg="password"><span class="grow">Alterar senha</span>${icon("chev", "chev")}</button>
        <button class="item" data-action="logout">${icon("exit")}<span class="grow">Sair da conta</span></button>
      </div>

      <div class="group-label">Uso</div>
      <div class="group">
        <label class="item"><span class="grow">Vibração ao tocar</span>
          <span class="switch"><input type="checkbox" data-setting="vibrate" ${state.settings.vibrate ? "checked" : ""}><span></span></span></label>
        <label class="item"><span class="grow">Manter tela ativa</span>
          <span class="switch"><input type="checkbox" data-setting="keepAwake" ${state.settings.keepAwake ? "checked" : ""}><span></span></span></label>
      </div>
      <p class="group-hint">“Manter tela ativa” impede que o celular apague a tela enquanto o app está aberto.${isIOS ? " No iPhone a vibração não é liberada para apps web." : ""}</p>

      ${isStandalone ? "" : `
      <div class="group-label">Instalar no celular</div>
      <div class="group"><div class="item"><ol class="steps">
        <li>No iPhone, abra este endereço no <b>Safari</b>.</li>
        <li>Toque em <b>Compartilhar</b> (quadrado com seta para cima).</li>
        <li>Escolha <b>Adicionar à Tela de Início</b> e confirme.</li>
        <li>No Android (Chrome): menu ⋮ → <b>Instalar app</b>.</li>
      </ol></div></div>`}

      ${u.is_admin ? `
      <div class="group-label">Equipe</div>
      <div class="group" id="users-box"><div class="item muted">Carregando…</div></div>
      <button class="btn block" data-cfg="add-user">${icon("plus")} Adicionar usuário</button>
      <div class="group-label">Integrações</div>
      <div class="group" id="integrations-box"><div class="item muted">Carregando…</div></div>
      <p class="group-hint">Cada sistema usa uma chave própria e aparece com o nome dele no histórico. No Claude não precisa de chave: adicione o endereço como conector e entre com seu usuário do estoque.</p>
      <button class="btn block" data-cfg="add-integration">${icon("plus")} Criar chave de integração</button>
      <div class="group-label">Produtos removidos</div>
      <div class="group" id="archived-box"><div class="item muted">Carregando…</div></div>
      <p class="group-hint">Produtos removidos somem da contagem, mas o histórico deles fica guardado para sempre.</p>` : ""}
    </div>`;
  if (u.is_admin) { loadUsers(); loadIntegrations(); loadArchived(); }
}

async function loadArchived() {
  const box = $("#archived-box");
  try {
    const list = await api("GET", "/products/archived");
    box.innerHTML = list.length ? list.map((p) => `
      <div class="user-row">
        <div class="grow"><div>${esc(p.name)}</div><div class="muted">${n(p.quantity)} ${esc(p.unit)}${p.archived_by ? " · removido por " + esc(p.archived_by) : ""}</div></div>
        <button class="btn small" data-restore="${p.id}">Restaurar</button>
      </div>`).join("") : `<div class="item muted">Nenhum produto removido.</div>`;
  } catch (e) {
    box.innerHTML = `<div class="item error">${esc(e.message)}</div>`;
  }
}

const LEVEL_LABELS = { leitura: "Só consulta", operacao: "Consulta e movimenta", admin: "Acesso total" };

function usedAt(v) {
  return v ? "último uso " + new Date(v).toLocaleString("pt-BR", { day: "2-digit", month: "2-digit", hour: "2-digit", minute: "2-digit" }) : "nunca usada";
}

async function loadIntegrations() {
  const box = $("#integrations-box");
  try {
    const d = await api("GET", "/integrations");
    const active = d.keys.filter((k) => !k.revoked_at);
    box.innerHTML = `
      <div class="user-row">
        <div class="grow"><div>Endereço do MCP</div><div class="muted break">${esc(d.mcp_url)}</div></div>
        <button class="btn small" data-copy="${esc(d.mcp_url)}">Copiar</button>
      </div>` + active.map((k) => `
      <div class="user-row">
        <div class="grow"><div>${esc(k.name)}</div><div class="muted">${LEVEL_LABELS[k.level]} · final ${esc(k.key_hint)} · ${usedAt(k.last_used_at)}</div></div>
        <button class="btn small danger" data-key-del="${k.id}" data-name="${esc(k.name)}">Revogar</button>
      </div>`).join("") + d.connections.map((c) => `
      <div class="user-row">
        <div class="grow"><div>${esc(c.client)} <span class="tag">${esc(c.user)}</span></div><div class="muted">${LEVEL_LABELS[c.level]} · ${usedAt(c.last_used_at)}</div></div>
        <button class="btn small danger" data-conn-del="${c.id}" data-name="${esc(c.client)}">Desconectar</button>
      </div>`).join("");
  } catch (e) {
    box.innerHTML = `<div class="item error">${esc(e.message)}</div>`;
  }
}

async function copyText(text) {
  try {
    await navigator.clipboard.writeText(text);
    toast("Copiado");
  } catch {
    toast("Não deu para copiar, selecione o texto", true);
  }
}

function integrationForm() {
  openModal(`
    <h2>Nova integração</h2>
    <label>Nome do sistema<input name="name" maxlength="40" required placeholder="Ex.: Pedidos"></label>
    <label>O que ele pode fazer<select name="level">
      <option value="leitura">Só consultar</option>
      <option value="operacao" selected>Consultar e movimentar</option>
      <option value="admin">Tudo, inclusive remover produtos</option>
    </select></label>
    <div class="modal-actions"><button class="btn" value="cancel">Cancelar</button><button class="btn primary" value="ok">Criar chave</button></div>`,
  async (a, fd) => {
    const r = await api("POST", "/integrations", { name: fd.get("name"), level: fd.get("level") });
    loadIntegrations();
    // abre depois que o modal atual fechar
    setTimeout(() => openModal(`
      <h2>Chave criada</h2>
      <p class="muted">Copie agora: por segurança, ela não aparece de novo.</p>
      <label>Chave de ${esc(r.integration.name)}<input name="key" readonly value="${esc(r.key)}"></label>
      <div class="modal-actions"><button class="btn" value="cancel">Fechar</button><button class="btn primary" value="copy">Copiar</button></div>`,
    async () => { await copyText(r.key); return false; }));
  });
}

async function loadUsers() {
  const box = $("#users-box");
  try {
    const users = await api("GET", "/users");
    box.innerHTML = users.map((x) => `
      <div class="user-row">
        <div class="grow"><div>${esc(x.name || x.username)} ${x.is_admin ? '<span class="tag">admin</span>' : ""}</div><div class="muted">${esc(x.username)}${!x.active ? " · desativado" : x.must_change_password ? " · aguardando 1º acesso" : ""}</div></div>
        ${!x.active ? `<button class="btn small" data-user-on="${x.id}">Reativar</button>`
          : `<button class="btn small" data-user-pass="${x.id}">Senha</button>${x.id !== state.user.id ? `<button class="btn small danger" data-user-del="${x.id}" data-name="${esc(x.username)}">Desativar</button>` : ""}`}
      </div>`).join("");
  } catch (e) {
    box.innerHTML = `<div class="item error">${esc(e.message)}</div>`;
  }
}

$("#view-config").addEventListener("change", (e) => {
  const k = e.target.dataset.setting;
  if (!k) return;
  state.settings[k] = e.target.checked;
  store.set("settings", state.settings);
  if (k === "keepAwake") applyWakeLock();
  if (k === "vibrate") haptic();
});

$("#view-config").addEventListener("click", async (e) => {
  const b = e.target.closest("[data-cfg], [data-user-pass], [data-user-del], [data-user-on], [data-restore], [data-copy], [data-key-del], [data-conn-del]");
  if (!b) return;
  if (b.dataset.cfg === "logout") {
    if (await confirmModal("Sair da conta?", "Você vai precisar entrar de novo neste aparelho.", "Sair", true)) logout();
  }
  if (b.dataset.cfg === "password") {
    openModal(`
      <h2>Alterar senha</h2>
      <label>Senha atual<input type="password" name="current" autocomplete="current-password" required></label>
      <label>Nova senha<input type="password" name="new" autocomplete="new-password" minlength="8" required></label>
      <div class="modal-actions"><button class="btn" value="cancel">Cancelar</button><button class="btn primary" value="ok">Salvar</button></div>`,
    async (a, fd) => {
      state.user = await api("PUT", "/me/password", { current: fd.get("current"), new: fd.get("new") });
      store.set("user", state.user);
      toast("Senha alterada");
    });
  }
  if (b.dataset.cfg === "add-user") {
    openModal(`
      <h2>Novo usuário</h2>
      <label>Nome<input name="name" maxlength="60" placeholder="Ex.: João"></label>
      <label>Usuário (login)<input name="username" autocapitalize="none" autocorrect="off" required placeholder="joao"></label>
      <label>Senha provisória<input type="text" name="password" minlength="8" autocomplete="off" required></label>
      <p class="muted">A pessoa vai criar a própria senha no primeiro acesso.</p>
      <label class="item"><span class="grow">Administrador</span><span class="switch"><input type="checkbox" name="is_admin"><span></span></span></label>
      <div class="modal-actions"><button class="btn" value="cancel">Cancelar</button><button class="btn primary" value="ok">Criar</button></div>`,
    async (a, fd) => {
      await api("POST", "/users", { name: fd.get("name"), username: fd.get("username"), password: fd.get("password"), is_admin: fd.get("is_admin") === "on" });
      toast("Usuário criado");
      loadUsers();
    });
  }
  if (b.dataset.cfg === "add-integration") integrationForm();
  if (b.dataset.copy) copyText(b.dataset.copy);
  if (b.dataset.keyDel || b.dataset.connDel) {
    const isKey = !!b.dataset.keyDel;
    if (await confirmModal(isKey ? "Revogar chave?" : "Desconectar?", `“${b.dataset.name}” perde o acesso ao estoque na hora. O que já foi registrado continua no histórico.`, isKey ? "Revogar" : "Desconectar", true)) {
      try { await api("DELETE", isKey ? `/integrations/${b.dataset.keyDel}` : `/integrations/connections/${b.dataset.connDel}`); toast("Acesso encerrado"); loadIntegrations(); } catch (err) { toast(err.message, true); }
    }
  }
  if (b.dataset.userPass) {
    openModal(`
      <h2>Redefinir senha</h2>
      <label>Senha provisória<input type="text" name="password" minlength="8" autocomplete="off" required></label>
      <p class="muted">No próximo acesso a pessoa terá que criar uma senha nova.</p>
      <div class="modal-actions"><button class="btn" value="cancel">Cancelar</button><button class="btn primary" value="ok">Salvar</button></div>`,
    async (a, fd) => {
      await api("PUT", `/users/${b.dataset.userPass}/password`, { password: fd.get("password") });
      toast("Senha atualizada");
    });
  }
  if (b.dataset.userDel) {
    if (await confirmModal("Desativar usuário?", `“${b.dataset.name}” perde o acesso na hora. O nome continua no histórico e dá para reativar depois.`, "Desativar", true)) {
      try { await api("DELETE", `/users/${b.dataset.userDel}`); toast("Usuário desativado"); loadUsers(); } catch (err) { toast(err.message, true); }
    }
  }
  if (b.dataset.userOn) {
    try { await api("POST", `/users/${b.dataset.userOn}/reactivate`); toast("Usuário reativado"); loadUsers(); } catch (err) { toast(err.message, true); }
  }
  if (b.dataset.restore) {
    try {
      await api("POST", `/products/${b.dataset.restore}/restore`);
      await loadProducts();
      toast("Produto restaurado");
      loadArchived();
    } catch (err) { toast(err.message, true); }
  }
});

/* ---------------- Inicialização ---------------- */

document.addEventListener("click", async (e) => {
  if (e.target.closest("[data-action='new-product']")) productForm(null);
  if (e.target.closest("[data-action='reload']")) { try { await loadProducts(); } catch (err) { toast(err.message, true); } render(); }
  if (e.target.closest("[data-action='logout']")) {
    if (await confirmModal("Sair da conta?", "Você vai precisar entrar de novo neste aparelho.", "Sair", true)) logout();
  }
});

window.addEventListener("hashchange", render);

// Atualiza números quando volta para o app (outro aparelho pode ter mexido)
document.addEventListener("visibilitychange", async () => {
  if (document.visibilityState !== "visible" || !state.token) return;
  if ([...pending.values()].some((v) => v > 0)) return;
  try { await loadProducts(); if (route() !== "historico" && !$("#modal").open) render(); } catch { /* offline */ }
});

async function startApp() {
  $("#login-view").classList.add("hidden");
  $("#app-view").classList.remove("hidden");
  try {
    state.user = await api("GET", "/me");
    store.set("user", state.user);
    if (state.user.must_change_password) { showFirstPassword(); return; }
    await loadProducts();
  } catch (e) {
    if (!state.token) return;
    toast(e.message, true);
  }
  render();
  applyWakeLock();
}

if ("serviceWorker" in navigator) {
  window.addEventListener("load", () => navigator.serviceWorker.register("/sw.js").catch(() => {}));
}

if (state.token) startApp(); else showLogin();
