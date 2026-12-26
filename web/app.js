import {createAtlas} from './map.js';

const $ = id => document.getElementById(id);
const modal = $('modal');
const quickSearch = $('quick-search');

const statuses = {alive: 'Жив', dead: 'Погиб', out: 'Вышел', run: 'Пробежка'};
const exitKinds = {normal: 'Обычный', car: 'Машина', un: 'ООН / UNTAR', solo: 'Соло'};
const pinKinds = {rally: 'Сбор', enemy: 'Контакт / ЧВК', loot: 'Лут / Квест', quest: 'Задача', note: 'Заметка'};
const guideKinds = {quest: 'Задания', build: 'Сборки', ammo: 'Патроны', tip: 'Советы', hideout: 'Убежище', map: 'Карты'};
const pages = ['raid', 'personal', 'reference', 'assistant'];

let state, me, raid, catalog, guides, maps, pendingSync, pollTimer, toastTimer, statusTimer;
let page = 'raid', panel = 'plan', changing = false;
let botUsername = 'efthelper_bot';
let modifiersCatalog = null;
let cultistCache = null;
let statusCache = null;
let seasonOpen = false;
let highlightedExit = '';
let modalPreserve = false;
let modalDraftState = null;

// Pass untrusted values only as text nodes or input values.
function el(tag, cls, ...children) {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  for (const child of children) if (child != null && child !== false) node.append(child);
  return node;
}
const text = (value, cls) => el('p', cls, value);
const small = (value, cls = '') => el('small', cls, value);
const row = (...nodes) => el('div', 'row', ...nodes);
const stack = (...nodes) => el('div', 'stack', ...nodes);
const badge = (value, cls = '') => el('span', `badge ${cls}`.trim(), value);

function icon(id) {
  const ns = 'http://www.w3.org/2000/svg';
  const svg = document.createElementNS(ns, 'svg');
  svg.classList.add('icon');
  svg.setAttribute('aria-hidden', 'true');
  const use = document.createElementNS(ns, 'use');
  use.setAttribute('href', `#${id}`);
  svg.append(use);
  return svg;
}
function button(label, glyph, click, cls = '') {
  const b = el('button', cls, glyph && icon(glyph), label);
  b.type = 'button';
  b.onclick = click;
  return b;
}
function tool(title, glyph, click, cls = '') {
  const b = button('', glyph, click, `tool ${cls}`.trim());
  b.title = title;
  b.setAttribute('aria-label', title);
  return b;
}
function heading(title, glyph, ...actions) {
  return el('div', 'heading', el('h2', '', glyph && icon(glyph), title), ...actions);
}
function external(url, title = 'Источник') {
  if (!/^https?:\/\//i.test(url)) return null;
  const a = el('a', 'external', title, icon('external'));
  a.href = url;
  a.target = '_blank';
  a.rel = 'noreferrer';
  return a;
}
function input(value = '', maxLength = 160, placeholder = '') {
  return Object.assign(el('input'), {value, maxLength, placeholder, required: true});
}
function countInput(value, min, max) {
  return Object.assign(el('input'), {value, min, max, type: 'number', inputMode: 'numeric', required: true});
}
function options(entries, labelText, value = '') {
  const select = el('select');
  select.setAttribute('aria-label', labelText);
  for (const [id, name] of Object.entries(entries)) select.add(new Option(name, id));
  select.value = value;
  return select;
}
const label = (title, control) => el('label', '', el('span', '', title), control);
function form(save, submit, ...nodes) {
  const btn = el('button', 'primary', save);
  btn.type = 'submit';
  const f = el('form', 'stack', ...nodes, btn);
  f.onsubmit = e => { e.preventDefault(); submit(); };
  return f;
}

function show(title, ...nodes) {
  const opts = (nodes.length && nodes[nodes.length - 1]?.__modalOpts) ? nodes.pop() : {};
  modalPreserve = opts.preserve !== false;
  modal.classList.toggle('wide', !!opts.wide);
  $('modal-title').textContent = title;
  $('modal-drift').hidden = true;
  $('contents').replaceChildren(...nodes);
  $('modal-error').hidden = true;
  if (!modal.open) modal.showModal();
  modal.scrollTop = 0;
  $('contents').querySelector('input:not([readonly]), textarea')?.focus();
}
$('close').onclick = () => modal.close();
modal.addEventListener('close', () => {
  if (!modal.open) {
    $('contents').replaceChildren();
    $('modal-drift').hidden = true;
    modal.classList.remove('wide');
    modalDraftState = null;
  }
});

function notify(message) {
  $('notice').textContent = message;
  $('notice').hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { $('notice').hidden = true; }, 3800);
}
function fail(err) {
  if (modal.open) {
    $('modal-error').hidden = false;
    $('modal-error').textContent = err.message;
    $('modal-error').scrollIntoView({block: 'nearest'});
  } else notify(err.message);
}
function confirmAction(title, description, submit, save, cls = 'primary') {
  show(title, text(description), row(button(save, null, submit, cls), button('Отмена', null, () => modal.close())));
}

function botLink(startParam = '') {
  const handle = botUsername || 'efthelper_bot';
  return startParam ? `https://t.me/${handle}?start=${encodeURIComponent(startParam)}` : `https://t.me/${handle}`;
}

async function api(path, body, signal, methodOverride) {
  let response;
  const opts = {cache: 'no-store', signal};
  if (methodOverride) {
    opts.method = methodOverride;
    if (body !== undefined) {
      opts.headers = {'Content-Type': 'application/json'};
      opts.body = JSON.stringify(body);
    }
  } else if (body !== undefined) {
    opts.method = 'POST';
    opts.headers = {'Content-Type': 'application/json'};
    opts.body = JSON.stringify(body);
  }
  try {
    response = await fetch(`/api/${path}`, opts);
  } catch {
    throw new Error('Нет связи со штабом. Проверьте подключение.');
  }
  if (response.status === 401 && path !== 'login' && path !== 'auth/telegram' && path !== 'me') {
    if (state) location.reload();
    return null;
  }
  const data = await response.json().catch(() => ({}));
  if (!response.ok) {
    const err = new Error(data.error || 'Штаб не принял запрос.');
    err.status = response.status;
    throw err;
  }
  return data;
}

// Single action: only destructive ops ('next','map') send strict revision.
// Concurrent player actions NEVER get rejected or wipe open modal drafts!
async function act(kind, details = {}, opts = {}) {
  if (changing) return fail(new Error('Дождитесь завершения предыдущего действия.'));
  changing = true;
  const payload = {kind, raid: raid.number, ...details};
  if (kind === 'next' || kind === 'map') payload.revision = state.revision;
  try {
    const result = await api('action', payload);
    if (!opts.keepModal) modal.close();
    if (result) apply(result);
    if (opts.toast) notify(opts.toast);
    return result;
  } catch (err) {
    if (err.status === 409) {
      const current = await api('state').catch(() => null);
      if (current) apply(current);
    }
    if (page === 'raid') renderRaid();
    fail(err);
    return null;
  } finally {
    changing = false;
  }
}

// Atomic batch actions via POST /api/actions (fallback to sequential if needed)
async function actBatch(actions, opts = {}) {
  if (!actions?.length) return null;
  if (changing) return fail(new Error('Дождитесь завершения предыдущего действия.'));
  changing = true;
  const stamped = actions.map(a => ({raid: raid.number, ...a}));
  try {
    const result = await api('actions', {actions: stamped});
    if (!opts.keepModal) modal.close();
    if (result) apply(result);
    if (opts.toast) notify(opts.toast);
    return result;
  } catch (err) {
    if (err.status === 409) {
      const current = await api('state').catch(() => null);
      if (current) apply(current);
    }
    fail(err);
    return null;
  } finally {
    changing = false;
  }
}

function apply(next) {
  if (!next) return;
  if (state && next.me !== state.me) { location.reload(); return; }
  if (state && next.revision < state.revision && next.seasonId === state.seasonId) return;
  const unchanged = state &&
    next.revision === state.revision &&
    next.ai === state.ai &&
    next.season === state.season &&
    next.seasonId === state.seasonId &&
    JSON.stringify(next.positions || {}) === JSON.stringify(state.positions || {});
  if (unchanged) return;

  // NEVER close an open modal or wipe user-typed draft on teammate background updates!
  if (modal.open && !changing && state && next.revision !== state.revision) {
    $('modal-drift').hidden = false;
  }

  const refresh = state && (state.season !== next.season || state.seasonId !== next.seasonId);
  state = next;
  if (refresh) {
    api('catalog').then(updated => {
      if (!updated) return;
      catalog = updated;
      indexCatalog();
      clearSearch();
      render();
    }).catch(fail);
  }
  raid = state.raid;
  me = state.players.find(p => p.id === state.me) || state.players[0];
  if (me) {
    $('nickname').textContent = me.name;
    $('avatar').textContent = initial(me);
  }
  render();
}

function indexCatalog() {
  maps = new Map((catalog.maps || []).map(m => [m.id, m]));
  // Ensure 12th map End of the Line is present cleanly if backend omits image
  if (maps.has('end-of-the-line')) {
    const eotl = maps.get('end-of-the-line');
    if (!eotl.image) eotl.image = '/maps/end-of-the-line.svg';
  }
  guides = new Map((catalog.guides || []).map(g => [g.id, g]));
}

function syncStatus(online) {
  $('sync-text').textContent = online ? 'СВЯЗЬ' : 'ОФЛАЙН';
  $('sync').classList.toggle('offline', !online);
  $('sync').title = online ? `Синхронизировано (rev ${state?.revision ?? 0}). Нажмите для обновления.` : 'Связь потеряна. Нажмите для переподключения.';
}

async function connect() {
  clearTimeout(pollTimer);
  pendingSync?.abort();
  const controller = pendingSync = new AbortController();
  let path = 'state';
  while (pendingSync === controller) {
    const timeout = setTimeout(() => controller.abort(), 35000);
    try {
      const next = await api(path, undefined, controller.signal);
      if (pendingSync !== controller || !next) return;
      apply(next);
      syncStatus(true);
      path = `changes?since=${state.revision}&ai=${state.ai}`;
    } catch {
      if (pendingSync !== controller) return;
      syncStatus(false);
      pollTimer = setTimeout(connect, 3500);
      return;
    } finally {
      clearTimeout(timeout);
    }
  }
}
$('sync').onclick = connect;
window.addEventListener('pageshow', e => { if (e.persisted && state) connect(); });
window.addEventListener('online', () => { if (state) connect(); });
window.addEventListener('offline', () => { if (state) syncStatus(false); });

// BSG Server Status + Catalog Freshness polling
async function refreshBsgStatus() {
  try {
    const st = await api('status');
    if (!st) return;
    statusCache = st;
    const dot = $('bsg-dot');
    const lbl = $('bsg-label');
    const raw = String(st.bsgStatus || '').toLowerCase();
    dot.className = 'dot';
    if (raw === 'ok' || raw.includes('stable') || raw.includes('online') || raw === '0') {
      lbl.textContent = 'BSG OK';
    } else if (raw.includes('update') || raw.includes('maint') || raw.includes('warn') || raw.includes('unstable') || raw === '1' || raw === '2') {
      dot.classList.add('warn');
      lbl.textContent = raw.includes('unstable') || raw === '2' ? 'BSG WARN' : 'BSG UPD';
    } else if (raw.includes('down') || raw.includes('err') || raw === '3') {
      dot.classList.add('bad');
      lbl.textContent = 'BSG DOWN';
    } else {
      dot.classList.add('off');
      lbl.textContent = 'EFT';
    }
    $('bsg-status').title = `${st.bsgMessage || 'Статус BSG'} · Каталог: ${st.catalogMode || 'local'} (${st.catalogRows || 0})`;
  } catch {
    $('bsg-dot').className = 'dot off';
  }
}

$('bsg-status').onclick = async () => {
  await refreshBsgStatus();
  const st = statusCache || {};
  const lines = stack(
    el('div', 'callout ' + (String(st.bsgStatus || '').toLowerCase().includes('ok') ? 'olive' : 'ochre'),
      `Серверы EFT: ${st.bsgStatus || 'неизвестно'}${st.bsgMessage ? ' — ' + st.bsgMessage : ''}`),
    text(`Каталог: ${st.catalogMode || 'local'} · записей: ${st.catalogRows ?? 0}`, 'mono'),
    text(st.season || state?.season || 'Локальные памятки'),
    small(`Радио-ИИ: ${st.aiOnline ? 'онлайн' : 'выкл'} · Активных eft-radio: ${st.radioActive ?? 0}`),
  );
  if (state?.admin) {
    lines.append(button('Обновить каталог сейчас', 'refresh', async () => {
      try {
        const res = await api('admin/refresh', {});
        notify(`Каталог обновлён (${res.guides ?? '?'} гайдов)`);
        catalog = await api('catalog');
        indexCatalog();
        await refreshBsgStatus();
        render();
        modal.close();
      } catch (err) { fail(err); }
    }, 'primary'));
  }
  show('СТАТУС СЕРВЕРОВ И КАТАЛОГА', lines);
};

// Collapse Assistant out of primary nav when offline; compact header toggle opens drawer/page
function updateAiChrome() {
  const online = !!state?.ai;
  $('nav-ai').hidden = !online;
  $('ai-pill').classList.toggle('online', online);
  $('ai-pill-text').textContent = online ? 'ИИ ON' : 'ИИ OFF';
  $('ai-pill').title = online ? 'Открыть радиопомощник ИИ' : 'Радио-ИИ сейчас выключен (клик для справки)';
}
$('ai-pill').onclick = () => {
  if (state?.ai) {
    navigate('assistant');
  } else {
    show('РАДИОПОМОЩНИК ИИ ОФЛАЙН',
      text('Мост OMP на основном ПК сейчас не подключён. Весь штаб, карты, квесты и справочник работают без ИИ.'),
      row(
        button('Быстрый поиск «Брать?»', 'search', () => { modal.close(); openQuickSearch(); }, 'primary'),
        button('Открыть вкладку ИИ', 'radio', () => { modal.close(); navigate('assistant'); })
      )
    );
  }
};

// ================= ZERO-FRICTION BOOT & AUTH =================
async function start(next) {
  $('boot').hidden = $('login').hidden = true;
  if (!next) {
    $('login').hidden = false;
    const link = $('bot-link');
    link.href = botLink();
    link.textContent = '@' + botUsername;
    return;
  }
  catalog = await api('catalog');
  if (!catalog) return start(null);
  indexCatalog();
  initFilters();
  $('app').hidden = false;
  apply(next);
  connect();
  refreshBsgStatus();
  clearInterval(statusTimer);
  statusTimer = setInterval(refreshBsgStatus, 90000);
}

function bootError(err) {
  $('boot').hidden = false;
  $('boot').replaceChildren(text(err.message, 'error'), button('Повторить', 'back', () => location.reload()));
}

async function boot() {
  try {
    // 1. Check /api/me first — NEVER triggers 401 console error!
    const info = await api('me');
    if (info?.botUsername) botUsername = info.botUsername;
    if (info?.authenticated && info.state) {
      await start(info.state);
      return;
    }

    // 2. Magic ?code=... auto-login (immediately scrub URL with replaceState)
    const params = new URLSearchParams(location.search);
    const magicCode = params.get('code')?.trim();
    if (magicCode) {
      params.delete('code');
      const cleanUrl = location.pathname + (params.toString() ? '?' + params.toString() : '') + location.hash;
      history.replaceState(null, '', cleanUrl);
      try {
        const result = await api('login', {code: magicCode, name: ''});
        if (result) {
          await start(result);
          return;
        }
      } catch (err) {
        await start(null);
        $('login-error').textContent = err.message;
        $('login-error').hidden = false;
        return;
      }
    }

    // 3. Telegram Mini App auto-login via initData HMAC-SHA256
    const tgInit = window.Telegram?.WebApp?.initData;
    if (tgInit && info?.telegramMiniApp !== false) {
      $('login').hidden = false;
      $('boot').hidden = true;
      $('tg-auto-note').hidden = false;
      try {
        window.Telegram.WebApp.ready?.();
        window.Telegram.WebApp.expand?.();
        const result = await api('auth/telegram', {initData: tgInit});
        if (result) {
          await start(result);
          return;
        }
      } catch (err) {
        $('tg-auto-note').hidden = true;
        $('login-error').textContent = err.message || 'Telegram-аккаунт ещё не в отряде. Введите код приглашения.';
        $('login-error').hidden = false;
        return;
      }
    }

    await start(null);
  } catch (err) {
    bootError(err);
  }
}

$('toggle-callsign').onclick = () => {
  const wrap = $('new-player-wrap');
  wrap.hidden = !wrap.hidden;
  $('toggle-callsign').textContent = wrap.hidden
    ? '+ Новый боец без Telegram (указать позывной)'
    : '− Скрыть поле позывного';
  if (!wrap.hidden) wrap.querySelector('input')?.focus();
};

$('auth').onsubmit = async e => {
  e.preventDefault();
  const f = e.target, submit = f.querySelector('button[type="submit"]');
  $('login-error').hidden = true;
  submit.disabled = true;
  try {
    const result = await api('login', {
      name: f.elements.name.value.trim(),
      code: f.elements.code.value.trim(),
    });
    f.reset();
    await start(result).catch(bootError);
  } catch (err) {
    $('login-error').textContent = err.message;
    $('login-error').hidden = false;
  } finally {
    submit.disabled = false;
  }
};

// ================= NAVIGATION & CTRL+K QUICK SEARCH =================
function navigate(next) {
  page = next;
  render();
  window.scrollTo(0, 0);
}
function render() {
  if (!state) return;
  updateAiChrome();
  for (const name of pages) $(name).hidden = page !== name;
  document.querySelectorAll('[data-page]').forEach(b => b.setAttribute('aria-current', b.dataset.page === page ? 'page' : 'false'));
  if (page === 'raid') renderRaid();
  if (page === 'personal') renderPersonal();
  if (page === 'reference') renderGuides();
  if (page === 'assistant') {
    $('ask').hidden = !state.ai;
    $('ai-status').textContent = state.ai
      ? 'Канал OMP активен. Не передавайте пароли и коды доступа. Условия рейда всегда сверяйте в клиенте.'
      : 'Радиомост ИИ сейчас отключён. Поиск по предметам, бартерам, крафтам и квестам работает локально в справочнике.';
  }
}
for (const b of document.querySelectorAll('[data-page]')) b.onclick = () => navigate(b.dataset.page);

function switchPanel(next) {
  panel = next;
  for (const b of document.querySelectorAll('[data-panel]')) {
    const active = panel === b.dataset.panel;
    b.setAttribute('aria-pressed', String(active));
    $(b.dataset.panel).classList.toggle('chosen', active);
  }
}
for (const b of document.querySelectorAll('[data-panel]')) b.onclick = () => switchPanel(b.dataset.panel);

// Ctrl+K Quick-Search Drawer ("Брать?") — stays right over the map!
let qsToken = 0;
function openQuickSearch(prefill = '') {
  if (!state) return;
  if (!quickSearch.open) quickSearch.showModal();
  const inp = $('qs-input');
  if (prefill) inp.value = prefill;
  inp.focus();
  inp.select();
  const totalNeeds = state.players.reduce((acc, p) => acc + (p.needs?.length || 0), 0);
  $('qs-squad-hint').textContent = `Активных нужд отряда: ${totalNeeds} · Введите название предмета, патрона или квеста (RU/EN).`;
  if (prefill) runQuickSearch(prefill);
}
async function runQuickSearch(term) {
  const q = term.trim();
  const box = $('qs-results');
  if (!q) { box.replaceChildren(); return; }
  const tok = ++qsToken;
  box.replaceChildren(text('Поиск по отряду и каталогу…', 'muted'));
  try {
    const hits = await api(`search?q=${encodeURIComponent(q)}`);
    if (tok !== qsToken) return;
    box.replaceChildren();
    if (q.length <= 64) {
      box.append(row(
        button(`+ В мой лут (FIR): ${q}`, 'plus', () => { quickSearch.close(); needForm(null, q, true); }, 'ochre-btn'),
        button(`+ В мой лут: ${q}`, 'plus', () => { quickSearch.close(); needForm(null, q, false); }),
      ));
    }
    if (!hits?.length) {
      box.append(text('Совпадений нет. Попробуйте короткое название или EN.', 'muted'));
      return;
    }
    for (const hit of hits.slice(0, 12)) {
      const guide = catalog.guides?.find(g => g.title === hit.title && g.url === hit.url);
      const isSquadNeed = hit.title.includes(' → ');
      const card = el('article', 'panel',
        row(el('h3', '', hit.title), isSquadNeed && badge('НУЖНО ОТРЯДУ', 'caution')),
        text(hit.text, 'prose'),
        guide ? guideActions(guide) : external(hit.url)
      );
      box.append(card);
    }
  } catch (err) {
    if (tok === qsToken) box.replaceChildren(text(err.message, 'error'));
  }
}
$('open-quick-search').onclick = () => openQuickSearch();
$('qs-close').onclick = () => quickSearch.close();
$('qs-form').onsubmit = e => { e.preventDefault(); runQuickSearch($('qs-input').value); };
document.addEventListener('keydown', e => {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
    if (!state) return;
    e.preventDefault();
    if (quickSearch.open) quickSearch.close();
    else openQuickSearch();
  }
});

// ================= HELPERS & MODALS =================
const initial = player => String.fromCodePoint((player?.name || '?').codePointAt(0)).toUpperCase();
const canManage = () => Boolean(me?.joined || state?.admin);
const undoButton = () => {
  const b = tool('Отменить моё последнее действие', 'back', () => act('undo', {}, {toast: 'Действие отменено'}));
  if (state?.canUndo === false) b.disabled = true;
  return b;
};

function edit(kind, title, initialValue = '', limit = 160, details = {}) {
  const field = input(initialValue, limit);
  const optional = kind === 'goal' || kind === 'keys';
  field.required = !optional;
  const nodes = [label(title, field)];
  let kindSel = null;
  if (kind === 'pin') {
    kindSel = options(pinKinds, 'Тип метки', 'rally');
    nodes.push(label('Тип метки', kindSel));
  }
  const f = form('Сохранить', () => {
    const extra = {...details, value: field.value.trim()};
    if (kindSel) extra.extra = kindSel.value;
    act(kind, extra);
  }, ...nodes);
  if (optional && initialValue) f.append(button('Очистить', 'cross', () => act(kind, {value: ''})));
  show(kind === 'pin' ? 'НОВАЯ МЕТКА НА КАРТЕ' : 'МОИ ДАННЫЕ', f);
}

function copyCode(labelText, value) {
  const field = input(value);
  field.readOnly = true;
  field.onclick = () => field.select();
  const copy = button(labelText, 'copy', async () => {
    try {
      await navigator.clipboard.writeText(value);
      copy.replaceChildren(icon('check'), 'Скопировано');
    } catch {
      field.focus(); field.select();
      copy.textContent = 'Выделено — нажмите Ctrl+C';
    }
  });
  return stack(field, copy);
}

// Structured Key Chips editor (add/toggle/remove instead of overwrite-only text!)
function playerKeys(p) {
  if (Array.isArray(p.keyList) && p.keyList.length) return p.keyList;
  if (p.keys) return p.keys.split(/[,;]+/).map(s => s.trim()).filter(Boolean);
  return [];
}

function openKeysModal() {
  const current = playerKeys(me);
  const keyInput = input('', 64, 'Например: Ключ 206, Ключ Таможни, 5000₽');
  const suggested = new Set();
  for (const id of me.tasks || []) {
    const g = guides.get(id);
    for (const k of g?.keys || []) if (!current.includes(k)) suggested.add(k);
  }
  const listNode = el('div', 'chips');
  if (current.length) {
    for (const k of current) {
      const x = el('button', 'chip-x', '×');
      x.type = 'button';
      x.title = `Убрать «${k}»`;
      x.onclick = async () => {
        await act('remove_key', {value: k}, {keepModal: true});
        openKeysModal();
      };
      listNode.append(el('span', 'chip', icon('key'), k, x));
    }
  } else {
    listNode.append(small('Ключи пока не добавлены.'));
  }

  const f = form('Добавить ключ', async () => {
    const val = keyInput.value.trim();
    if (!val) return;
    const res = await act('add_key', {value: val}, {keepModal: true});
    if (res) openKeysModal();
  }, label('Добавить ключ или снаряжение', keyInput));

  const nodes = [listNode, f];
  if (suggested.size) {
    const sugRow = el('div', 'chips');
    for (const k of suggested) {
      sugRow.append(button(`+ ${k}`, 'key', async () => {
        const res = await act('add_key', {value: k}, {keepModal: true});
        if (res) openKeysModal();
      }));
    }
    nodes.push(small('Из ваших активных заданий (клик — добавить):'), sugRow);
  }
  show('МОИ КЛЮЧИ И СНАРЯЖЕНИЕ', ...nodes);
}

// ================= PROFILE, RADIO TOKEN, TARKOVTRACKER & ADMIN =================
async function openAccessModal(kind, multi = false) {
  try {
    const body = kind === 'invite' ? {multi} : {};
    const res = await api(kind, body);
    const code = res.code;
    const magicUrl = `${location.origin}/?code=${encodeURIComponent(code)}`;
    const tgCmd = `/start ${code}`;
    const nodes = [
      el('div', 'callout ' + (multi ? 'ochre' : 'untar'),
        kind === 'pair'
          ? 'Личный одноразовый код (10 мин). Никому не передавайте.'
          : multi
            ? 'Многоразовая ссылка приглашения отряда. Можно отозвать в любой момент.'
            : 'Одноразовое приглашение для одного бойца (10 мин).'),
      small('Магическая ссылка (открыл — сразу вошёл):'),
      copyCode('Копировать ссылку входа', magicUrl),
      small('Код для ручного ввода:'),
      copyCode('Копировать код', code),
      small(`Для привязки Telegram отправьте в личку @${botUsername}:`),
      copyCode('Копировать команду Telegram', tgCmd),
    ];
    if (kind === 'invite' && multi && state.admin) {
      nodes.push(button('Отозвать многоразовый инвайт', 'cross', async () => {
        try {
          await api('invite', undefined, undefined, 'DELETE');
          notify('Инвайт отряда отозван');
          modal.close();
        } catch (err) { fail(err); }
      }, 'danger'));
    }
    show(kind === 'pair' ? 'ЛИЧНЫЙ КОД ВХОДА' : (multi ? 'ОБЩИЙ ИНВАЙТ ОТРЯДА' : 'ПРИГЛАШЕНИЕ БОЙЦА'), ...nodes);
  } catch (err) { fail(err); }
}

async function openRadioPairing() {
  const nodes = [
    el('div', 'callout olive',
      '100% безопасно для BattlEye: eft-radio.exe только читает текстовые логи EFT, имена скриншотов PrtScn (координаты GPS) и глобальные хоткеи Ctrl+Alt+1..5. Без оверлеев и чтения памяти.'),
    small(`Текущий статус вашего радио: ${me.radioOnline ? 'ПОДКЛЮЧЕНО' : 'не в сети'}`),
    row(
      button('Выдать / обновить токен Radio', 'radio', async () => {
        try {
          const {token, portalUrl} = await api('radio/token', {});
          const url = portalUrl || location.origin;
          const psCmd = `.\\deploy\\bridge.ps1 -PortalUrl "${url}" -Token "${token}"`;
          const exeCmd = `.\\eft-radio.exe radio --portal "${url}" --token "${token}"`;
          show('EFT-RADIO // ГОТОВО К ЗАПУСКУ',
            el('div', 'callout untar', 'Токен показан один раз. Запустите команду ниже в PowerShell на игровом ПК:'),
            small('Автозапуск через скрипт (Windows):'),
            copyCode('Копировать команду PowerShell', psCmd),
            small('Или прямой запуск бинарника:'),
            copyCode('Копировать команду eft-radio.exe', exeCmd),
            small('Хоткеи в игре: Ctrl+Alt+1 Машина уехала · 2 ООН враждебна · 3 Погиб · 4 Точка сбора · 5 План Б · PrtScn = GPS на карту.'),
          );
        } catch (err) { fail(err); }
      }, 'primary'),
      button('Отозвать мой токен', 'cross', async () => {
        try {
          await api('radio/token', undefined, undefined, 'DELETE');
          notify('Токен eft-radio отозван');
          modal.close();
        } catch (err) { fail(err); }
      }, 'danger')
    ),
  ];
  show('EFT-RADIO // АВТОМАТИКА И GPS', ...nodes);
}

function openTrackerSync() {
  const tokenInp = input('', 128, 'API v2 token с tarkovtracker.org');
  tokenInp.required = false;
  const f = form('Сохранить и синхронизировать', async () => {
    try {
      const res = await api('sync/tarkovtracker', {token: tokenInp.value.trim(), sync: true});
      if (res?.state) apply(res.state);
      notify(`TarkovTracker: синхронизировано активных ${res.syncedTasks ?? 0}, сдано ${res.syncedDone ?? 0}`);
      modal.close();
    } catch (err) { fail(err); }
  },
    text('Подтянет ваши активные и завершённые задания из TarkovTracker v2 (токен хранится приватно на сервере).'),
    small(`Статус привязки: ${me.trackerLinked ? 'привязан' : 'не подключён'}`),
    label('Токен TarkovTracker API v2', tokenInp)
  );
  const actions = row();
  if (me.trackerLinked) {
    actions.append(
      button('Синхронизировать сейчас', 'refresh', async () => {
        try {
          const res = await api('sync/tarkovtracker', {sync: true});
          if (res?.state) apply(res.state);
          notify(`Синхронизация: активных ${res.syncedTasks ?? 0}, сдано ${res.syncedDone ?? 0}`);
          modal.close();
        } catch (err) { fail(err); }
      }, 'checked'),
      button('Отключить', 'cross', async () => {
        try {
          const res = await api('sync/tarkovtracker', {disconnect: true});
          if (res?.state) apply(res.state);
          notify('TarkovTracker отключён');
          modal.close();
        } catch (err) { fail(err); }
      }, 'danger')
    );
  }
  show('TARKOVTRACKER V2 SYNC', f, actions.childElementCount ? actions : null);
}

function openAdminPanel() {
  const membersList = stack();
  for (const p of state.players) {
    const controls = row();
    if (p.id !== me.id) {
      controls.append(
        button(p.joined ? 'Убрать с рейда' : 'Добавить в рейд', null, () => act('join', {target: p.id, on: !p.joined}, {keepModal: true})),
        raid.active && p.joined && button('Погиб', 'skull', () => act('status', {target: p.id, value: 'dead'}, {keepModal: true}), 'danger'),
        raid.active && p.joined && button('Вышел', 'check', () => act('status', {target: p.id, value: 'out'}, {keepModal: true}), 'checked'),
        button('Кик', 'cross', () => confirmAction(`Исключить ${p.name}?`, 'Игрок потеряет доступ к штабу и его сессии будут отозваны.', async () => {
          try {
            const st = await api('admin/kick', {playerId: p.id});
            if (st) apply(st);
            notify(`${p.name} исключён`);
            modal.close();
          } catch (err) { fail(err); }
        }, 'Исключить', 'danger'), 'danger')
      );
    }
    membersList.append(el('div', 'entry',
      row(el('strong', '', p.name), badge(p.joined ? statuses[p.status] || 'В рейде' : 'Вне рейда')),
      controls.childElementCount ? controls : small('Вы (командир)')
    ));
  }

  const ops = stack(
    row(
      button('Обновить каталог Tarkov.dev', 'refresh', async () => {
        try {
          const r = await api('admin/refresh', {});
          notify(`Каталог обновлён (${r.guides ?? 0} записей)`);
          catalog = await api('catalog');
          indexCatalog();
          render();
        } catch (err) { fail(err); }
      }),
      button('Инвайт (1 боец)', 'team', () => openAccessModal('invite', false)),
      button(state.hasMultiInvite ? 'Общий инвайт (активен)' : 'Общий инвайт отряда', 'team', () => openAccessModal('invite', true), state.hasMultiInvite ? 'ochre-btn' : ''),
    ),
    row(
      button('Сбросить все веб-сессии', 'shield', () => confirmAction('Сбросить все сессии?', 'Всем бойцам придётся войти заново через /web или Telegram Mini App.', async () => {
        try {
          await api('admin/revoke-sessions', {});
          notify('Все сессии отозваны');
          location.reload();
        } catch (err) { fail(err); }
      }, 'Отозвать все', 'danger')),
      button('Новый вайп / сброс сезона', 'warn', () => confirmAction(
        'НОВЫЙ ВАЙП / СБРОС СЕЗОНА?',
        'Перед сбросом сервер сделает бэкап базы. Состав отряда и привязка Telegram СОХРАНЯТСЯ. Все квесты, нужды лута, ключи, модификаторы и правки выходов будут обнулены.',
        async () => {
          try {
            const st = await api('admin/wipe', {confirm: true});
            if (st) apply(st);
            notify('Сезон сброшен для нового вайпа (бэкап сохранён)');
            modal.close();
          } catch (err) { fail(err); }
        },
        'ПОДТВЕРДИТЬ СБРОС ВАЙПА',
        'danger'
      ), 'danger')
    ),
    el('h3', '', 'УПРАВЛЕНИЕ БОЙЦАМИ (AFK / ВЫБЫВШИЕ)'),
    membersList
  );
  show('КОМАНДНЫЙ ПУЛЬТ // ADMIN', ops, {__modalOpts: {wide: true}});
}

function profile() {
  const actions = stack(
    button('Сменить позывной', 'edit', () => edit('name', 'Позывной', me.name, 32)),
    button('EFT-Radio · GPS и хоткеи', 'radio', openRadioPairing, 'untar-btn'),
    button('Модификаторы UNTAR (56 перков)', 'sliders', openModifiersBuilder),
    button('TarkovTracker v2 синхронизация', 'refresh', openTrackerSync),
    button('Личный код / ссылка входа', 'key', () => openAccessModal('pair', false)),
  );
  if (state.admin) {
    actions.append(button('Командный пульт (Admin / AFK / Вайп)', 'shield', openAdminPanel, 'ochre-btn'));
  }
  actions.append(button('Выйти из штаба', 'exit', () => confirmAction(
    'Выйти из штаба?',
    'Для повторного входа понадобится /web или Telegram Mini App.',
    async () => {
      try { await api('logout', {}); location.reload(); } catch (err) { fail(err); }
    }, 'Выйти', 'danger'
  )));
  show(`${me.name} · ПРОФИЛЬ`, actions, small(state.season), external(botLink(), '@' + botUsername));
}
$('profile').onclick = profile;

// ================= SEASON 2 UNTAR 56 MODIFIERS BUILDER =================
async function loadModifiersCatalog() {
  if (modifiersCatalog) return modifiersCatalog;
  try {
    const data = await api('modifiers');
    if (data?.modifiers?.length) {
      modifiersCatalog = data.modifiers;
      return modifiersCatalog;
    }
  } catch {}
  // Full 56-perk Season 2 UNTAR Control fallback (aligned with tarkovhideout.com/season-2 hyphenated IDs)
  modifiersCatalog = [
    // 31 Positive (-1 to -8 pts)
    {id: 'lockpicker', name: 'Взломщик (Lockpicker)', nameEn: 'Lockpicker', points: -1, category: 'positive', summary: 'Взлом навесных замков мультитулом Leatherman.', flag: 'lockpicker'},
    {id: 'introvert', name: 'Интроверт (Introvert)', nameEn: 'Introvert', points: -1, category: 'positive', summary: '+30% опыта навыков в соло.', conflicts: ['extrovert', 'average', 'incompetent'], flag: 'introvert'},
    {id: 'tap-rack-roll', name: 'Tap, Rack, Roll', nameEn: 'Tap, Rack, Roll', points: -1, category: 'positive', summary: 'Устранение неполадок 40, без осмотра оружия.', conflicts: ['average']},
    {id: 'juice-time', name: 'Время сока (Juice Time)', nameEn: 'Juice Time', points: -1, category: 'positive', summary: 'Соки дают обезболивающий эффект на 240с.'},
    {id: 'diet', name: 'Диета (Diet)', nameEn: 'Diet', points: -1, category: 'positive', summary: '−50% расход еды и воды.'},
    {id: 'lucky', name: 'Везунчик (Lucky)', nameEn: 'Lucky', points: -1, category: 'positive', summary: 'Повышенная удача.', conflicts: ['unlucky']},
    {id: 'enhanced-secure-container', name: 'Улучшенный подсумок (Epsilon X)', nameEn: 'Enhanced Secure Container', points: -2, category: 'positive', summary: 'Epsilon X сохраняет FIR в подсумке после гибели!', conflicts: ['broken-secure-container', 'zero-to-hero'], flag: 'firPouch'},
    {id: 'fast-crafting', name: 'Быстрый крафт (Fast Crafting)', nameEn: 'Fast Crafting', points: -2, category: 'positive', summary: 'Крафтинг 40 +100% XP.', conflicts: ['average']},
    {id: 'refs-builders', name: 'Строители Рефа (Ref\'s Builders)', nameEn: 'Ref\'s Builders', points: -2, category: 'positive', summary: 'Улучшение Убежища за GP и медали Lega.', conflicts: ['advanced-hideout']},
    {id: 'kleptomaniac', name: 'Клептоман (Kleptomaniac)', nameEn: 'Kleptomaniac', points: -2, category: 'positive', summary: 'Поиск 40 +100% XP.', conflicts: ['average', 'three-fingered', 'shaky-aim']},
    {id: 'friends-extract', name: 'Дружеский выход (Friend\'s Extract)', nameEn: 'Friend\'s Extract', points: -2, category: 'positive', summary: '+1 дополнительный выход Диких для ЧВК!'},
    {id: 'heavyweight', name: 'Тяжеловес (Heavyweight)', nameEn: 'Heavyweight', points: -2, category: 'positive', summary: '−5% скорость, +30 кг переносимого веса.', conflicts: ['sprinter']},
    {id: 'sailors-nostalgia', name: 'Ностальгия моряка', nameEn: 'Sailor\'s Nostalgia', points: -2, category: 'positive', summary: 'Консервы дают +1 HP реген на 600с.'},
    {id: 'street-tax', name: 'Уличный налог (Street Tax)', nameEn: 'Street Tax', points: -2, category: 'positive', summary: 'Еженедельная дань от Диких.'},
    {id: 'the-tarkov-shooter', name: 'Тарковский стрелок', nameEn: 'The Tarkov Shooter', points: -2, category: 'positive', summary: 'Болтовые винтовки ур. 51.', conflicts: ['average', 'shaky-aim']},
    {id: 'hypodipsia', name: 'Гиподипсия', nameEn: 'Hypodipsia', points: -2, category: 'positive', summary: '−50% расход гидратации.', conflicts: ['polydipsia']},
    {id: 'polyphagia', name: 'Полифагия', nameEn: 'Polyphagia', points: -2, category: 'positive', summary: '−45% расход энергии.', conflicts: ['youth', 'chronic-fatigue-syndrome']},
    {id: 'sturdy-bones', name: 'Крепкие кости (Sturdy Bones)', nameEn: 'Sturdy Bones', points: -2, category: 'positive', summary: '−50% шанс перелома, −30% урон от падения.', conflicts: ['osteoporosis']},
    {id: 'peacekeepers-insurance', name: 'Страховка Миротворца', nameEn: 'Peacekeeper\'s Insurance', points: -4, category: 'positive', summary: 'Страховка за Евро вопреки глобальному No Insurance.', flag: 'pkInsurance'},
    {id: 'safecracker', name: 'Медвежатник (Safecracker)', nameEn: 'Safecracker', points: -4, category: 'positive', summary: '50% шанс не потратить прочность ключа/карты.', flag: 'safecracker'},
    {id: 'cold-blooded', name: 'Хладнокровный (Cold-Blooded)', nameEn: 'Cold-Blooded', points: -4, category: 'positive', summary: 'Хуже заметен в тепловизорах.'},
    {id: 'advanced-hideout', name: 'Продвинутое Убежище', nameEn: 'Advanced Hideout', points: -4, category: 'positive', summary: 'Предпостроенные модули (Биткоин/Спортзал/Ящик Диких).', conflicts: ['refs-builders']},
    {id: 'bushborne', name: 'Дитя кустов (Bushborne)', nameEn: 'Bushborne', points: -4, category: 'positive', summary: '−75% шума в кустах, без замедления.'},
    {id: 'sprinter', name: 'Спринтер (Sprinter)', nameEn: 'Sprinter', points: -4, category: 'positive', summary: '+15% скорость спринта.', conflicts: ['third-leg', 'marathon-runner', 'heavyweight']},
    {id: 'prodigy', name: 'Вундеркинд (Prodigy)', nameEn: 'Prodigy', points: -4, category: 'positive', summary: '+20% опыт навыков.', conflicts: ['average', 'incompetent']},
    {id: 'marathon-runner', name: 'Марафонец (Marathon Runner)', nameEn: 'Marathon Runner', points: -5, category: 'positive', summary: '−25% расход выносливости.', conflicts: ['sprinter']},
    {id: 'youth', name: 'Молодость (Youth)', nameEn: 'Youth', points: -6, category: 'positive', summary: '−20% расход энергии, +25 стамины.', conflicts: ['polyphagia', 'chronic-fatigue-syndrome', 'exhaustion']},
    {id: 'hercules', name: 'Геркулес (Hercules)', nameEn: 'Hercules', points: -6, category: 'positive', summary: 'Сила и Выносливость сразу ур. 20.', conflicts: ['average']},
    {id: 'thrombophilia', name: 'Тромбофилия', nameEn: 'Thrombophilia', points: -6, category: 'positive', summary: '−100% шанс кровотечения.', conflicts: ['hemophilia', 'coagulopathy']},
    {id: 'average', name: 'Середнячок (Average)', nameEn: 'Average', points: -8, category: 'positive', summary: 'Все навыки зафиксированы на ур. 30.', conflicts: ['prodigy', 'hercules', 'the-tarkov-shooter', 'incompetent', 'tap-rack-roll', 'fast-crafting', 'kleptomaniac', 'introvert', 'extrovert']},
    {id: 'kappa-protocol', name: 'Протокол Каппа (Kappa Protocol)', nameEn: 'Kappa Protocol', points: -8, category: 'positive', summary: 'Старт с контейнером Каппа.', conflicts: ['zero-to-hero']},
    // 25 Negative (+1 to +8 pts)
    {id: 'well-that-hurt', name: 'Было больно (Well, That Hurt)', nameEn: 'Well, That Hurt', points: 1, category: 'negative', summary: '+33% расход аптечек.'},
    {id: 'polydipsia', name: 'Полидипсия', nameEn: 'Polydipsia', points: 1, category: 'negative', summary: '+25% расход воды.', conflicts: ['hypodipsia']},
    {id: 'chronic-fatigue-syndrome', name: 'Хроническая усталость', nameEn: 'Chronic Fatigue Syndrome', points: 1, category: 'negative', summary: '+20% расход энергии.', conflicts: ['polyphagia', 'youth']},
    {id: 'third-leg', name: 'Третья нога (Third Leg)', nameEn: 'Third Leg', points: 1, category: 'negative', summary: '−2% скорость, −5% цены у Терапевта.', conflicts: ['sprinter', 'personality-vacuum']},
    {id: 'unlucky', name: 'Невезучий (Unlucky)', nameEn: 'Unlucky', points: 1, category: 'negative', summary: 'Пониженная удача.', conflicts: ['lucky']},
    {id: 'schizo', name: 'Шизофрения (Schizo)', nameEn: 'Schizo', points: 2, category: 'negative', summary: 'Фантомные звуки в рейде.'},
    {id: 'no-repairs', name: 'Без ремонта (No Repairs)', nameEn: 'No Repairs', points: 2, category: 'negative', summary: 'Нельзя ремонтировать снаряжение у торговцев.', flag: 'noRepairs'},
    {id: 'loose-tongue', name: 'Болтливый (Loose Tongue)', nameEn: 'Loose Tongue', points: 2, category: 'negative', summary: 'Случайные реплики персонажа.'},
    {id: 'three-fingered', name: 'Трёхпалый (Three-Fingered)', nameEn: 'Three-Fingered', points: 2, category: 'negative', summary: '15% шанс уронить магазин при перезарядке.', conflicts: ['kleptomaniac']},
    {id: 'no-love-from-fence', name: 'Немилость Скупщика', nameEn: 'No Love From Fence', points: 2, category: 'negative', summary: '−7.0 репутации Скупщика.', flag: 'fenceDisapproves'},
    {id: 'zero-to-hero', name: 'Из грязи в князи (Zero to Hero)', nameEn: 'Zero to Hero', points: 2, category: 'negative', summary: 'Пустой стартовый схрон.', conflicts: ['kappa-protocol', 'enhanced-secure-container']},
    {id: 'hemophilia', name: 'Гемофилия', nameEn: 'Hemophilia', points: 2, category: 'negative', summary: '+70% шанс кровотечения.', conflicts: ['thrombophilia']},
    {id: 'osteoporosis', name: 'Остеопороз', nameEn: 'Osteoporosis', points: 2, category: 'negative', summary: '+50% шанс перелома и урона от падения.', conflicts: ['sturdy-bones']},
    {id: 'dr-jekyll', name: 'Доктор Джекил (Dr. Jekyll)', nameEn: 'Dr. Jekyll', points: 2, category: 'negative', summary: 'Свежая рана держится весь рейд.'},
    {id: 'allergic', name: 'Аллергик (Allergic)', nameEn: 'Allergic', points: 2, category: 'negative', summary: 'Аллергия на 4 случайных медикамента/продукта.'},
    {id: 'extrovert', name: 'Экстраверт (Extrovert)', nameEn: 'Extrovert', points: 3, category: 'negative', summary: '−30% опыта навыков в соло.', conflicts: ['introvert', 'average'], flag: 'extrovert'},
    {id: 'shaky-aim', name: 'Дрожащие руки (Shaky Aim)', nameEn: 'Shaky Aim', points: 3, category: 'negative', summary: '>3с в прицеле = тремор, боль, туннельное зрение.', conflicts: ['kleptomaniac', 'the-tarkov-shooter']},
    {id: 'no-scav-runs', name: 'Без рейдов за Дикого', nameEn: 'No Scav Runs', points: 3, category: 'negative', summary: 'Рейды за Дикого заблокированы.', flag: 'noScav'},
    {id: 'coagulopathy', name: 'Коагулопатия', nameEn: 'Coagulopathy', points: 3, category: 'negative', summary: 'Все кровотечения — тяжёлые.', conflicts: ['thrombophilia']},
    {id: 'deadline', name: 'Дедлайн 30 дней (Deadline)', nameEn: 'Deadline', points: 4, category: 'negative', summary: '30 дней на завершение концовки до принудительного сброса.'},
    {id: 'exhaustion', name: 'Истощение (Exhaustion)', nameEn: 'Exhaustion', points: 5, category: 'negative', summary: '−20 выносливости рук и ног.', conflicts: ['youth']},
    {id: 'personality-vacuum', name: 'Вакуум личности', nameEn: 'Personality Vacuum', points: 6, category: 'negative', summary: '+50% цены у торговцев, нет XP Харизмы.', conflicts: ['third-leg']},
    {id: 'broken-secure-container', name: 'Сломанный подсумок', nameEn: 'Broken Secure Container', points: 6, category: 'negative', summary: 'В подсумок влезают только деньги/ключи/жетоны/стимуляторы/доксы.', conflicts: ['enhanced-secure-container'], flag: 'brokenPouch'},
    {id: 'incompetent', name: 'Некомпетентный (Incompetent)', nameEn: 'Incompetent', points: 8, category: 'negative', summary: '−100% прокачки навыков.', conflicts: ['average', 'prodigy', 'introvert']},
    {id: 'no-flea-market', name: 'Без Барахолки (No Flea Market)', nameEn: 'No Flea Market', points: 8, category: 'negative', summary: 'Барахолка навсегда закрыта даже после Peace Market.', flag: 'noFlea'},
  ];
  return modifiersCatalog;
}

async function openModifiersBuilder() {
  const list = await loadModifiersCatalog();
  const selected = new Set(me.modifiers || []);
  let filterText = '';
  let filterCat = 'all';

  const gaugePoints = el('span', 'mod-points');
  const gaugeHint = small('');
  const grid = el('div', 'mod-grid');
  const searchInp = input('', 48, 'Фильтр модификаторов…');
  searchInp.required = false;

  const catSel = options({all: 'Все модификаторы', positive: 'Положительные (−очки)', negative: 'Отрицательные (+очки)', picked: 'Только выбранные'}, 'Категория', 'all');

  function calcPoints() {
    let pts = 0;
    for (const m of list) if (selected.has(m.id)) pts += (m.points || 0);
    return pts;
  }

  function hasConflict(mod) {
    for (const c of mod.conflicts || []) if (selected.has(c)) return true;
    for (const m of list) {
      if (selected.has(m.id) && (m.conflicts || []).includes(mod.id)) return true;
    }
    return false;
  }

  function paint() {
    const pts = calcPoints();
    gaugePoints.textContent = `БАЛАНС: ${pts >= 0 ? '+' : ''}${pts} ОЧК.`;
    gaugePoints.classList.toggle('negative', pts < 0);
    gaugeHint.textContent = pts < 0
      ? 'Отрицательный баланс — добавьте негативные модификаторы до ≥ 0.'
      : `Выбрано: ${selected.size} · Баланс валиден для создания персонажа.`;

    const q = filterText.trim().toLowerCase();
    const filtered = list.filter(m => {
      if (filterCat === 'picked' && !selected.has(m.id)) return false;
      if (filterCat === 'positive' && !(m.points < 0)) return false;
      if (filterCat === 'negative' && !(m.points > 0)) return false;
      if (q && !`${m.name} ${m.nameEn || ''} ${m.summary || ''}`.toLowerCase().includes(q)) return false;
      return true;
    });

    grid.replaceChildren(...filtered.map(m => {
      const isPicked = selected.has(m.id);
      const conflicted = !isPicked && hasConflict(m);
      const card = document.createElement('button');
      card.type = 'button';
      card.className = 'mod-card' + (isPicked ? ' selected' : '') + (conflicted ? ' conflict' : '');
      const ptsTag = el('span', 'mod-card-pts ' + (m.points > 0 ? 'pos' : 'neg'), `${m.points > 0 ? '+' : ''}${m.points}`);
      card.append(
        el('div', 'mod-card-head', el('span', 'mod-card-name', m.name), ptsTag),
        small(m.summary || m.nameEn || '')
      );
      card.onclick = () => {
        if (isPicked) {
          selected.delete(m.id);
        } else {
          if (conflicted) {
            notify('Конфликт с уже выбранным модификатором');
            return;
          }
          selected.add(m.id);
        }
        paint();
      };
      return card;
    }));
  }

  searchInp.oninput = () => { filterText = searchInp.value; paint(); };
  catSel.onchange = () => { filterCat = catSel.value; paint(); };
  paint();

  show('UNTAR CONTROL // МОДИФИКАТОРЫ ПЕРСОНАЖА',
    el('div', 'mod-gauge', gaugePoints, gaugeHint),
    row(searchInp, catSel),
    grid,
    row(
      button('Сохранить в профиль', 'check', () => act('set_modifiers', {items: [...selected]}, {toast: 'Модификаторы сохранены'}), 'primary'),
      button('Сбросить всё', 'cross', () => { selected.clear(); paint(); })
    ),
    {__modalOpts: {wide: true}}
  );
}

function renderModifierTags(p) {
  const f = p.modifierFlags || {};
  const tags = [];
  if (f.firPouch) tags.push(['FIR POUCH', 'good']);
  if (f.brokenPouch) tags.push(['NO POUCH', 'bad']);
  if (f.noFlea) tags.push(['NO FLEA', 'bad']);
  if (f.pkInsurance) tags.push(['PK INS', 'untar']);
  if (f.lockpicker) tags.push(['LOCKPICK', 'good']);
  if (f.safecracker) tags.push(['SAFECRACK', 'good']);
  if (f.noScav) tags.push(['NO SCAV', 'bad']);
  if (f.noRepairs) tags.push(['NO REPAIR', 'bad']);
  if (f.extrovert) tags.push(['EXTROVERT', '']);
  if (f.introvert) tags.push(['INTROVERT', '']);
  if (!tags.length) return null;
  return el('div', 'mod-tags', ...tags.map(([lbl, cls]) => el('span', `mod-tag ${cls}`.trim(), lbl)));
}

// ================= RAID WORKSPACE =================
function selectMap() {
  const recId = raid.recommendedMap;
  const choices = catalog.maps.map(map => {
    const selected = map.id === raid.map;
    const rec = recId && map.id === recId && !selected;
    const b = button(rec ? `${map.name} ★` : map.name, selected ? 'check' : 'map', () => act('map', {value: map.id}), rec ? 'checked' : '');
    b.disabled = selected;
    return b;
  });
  show('ЛОКАЦИЯ РЕЙДА (12 КАРТ)',
    small('Смена карты сбросит готовность и временные метки. Сохранённые правила выходов UNTAR останутся.'),
    el('div', 'choices', ...choices)
  );
}

function launch() {
  const members = state.players.filter(p => p.joined);
  const notReady = members.filter(p => !p.ready).map(p => p.name);
  show('ВЫХОД В РЕЙД',
    text(`${maps.get(raid.map)?.name || raid.map} · ${members.map(p => p.name).join(', ')}`),
    el('div', 'callout ' + (notReady.length ? 'ochre' : 'olive'), notReady.length ? `Не готовы: ${notReady.join(', ')}` : 'Все бойцы готовы к высадке'),
    small('Опоздавшие смогут присоединиться позже. После спавна сверяйте выходы по O·O или кликом по карте.'),
    button('НАЧАТЬ РЕЙД', 'arrow', () => act('launch'), 'primary')
  );
}

function nextRaid() {
  const pending = state.players.filter(p => p.needs?.some(n => n.found)).map(p => p.name);
  const warning = pending.length ? `Неразобранные находки останутся у: ${pending.join(', ')}. ` : '';
  confirmAction(
    'СЛЕДУЮЩИЙ РЕЙД?',
    warning + 'Сбросим метки, статусы и подтверждения этого рейда. Правки выходов UNTAR, состав, квесты и список лута сохранятся.',
    () => act('next'),
    'В ЛОББИ СБОРА'
  );
}

function renderRaid() {
  const map = maps.get(raid.map) || catalog.maps[0];
  const members = state.players.filter(p => p.joined);
  const phase = raid.active ? `LIVE · ${raid.group ? 'ГРУППА' : 'СОЛО'}` : 'СБОР';
  $('phase').textContent = `РЕЙД ${String(raid.number).padStart(2, '0')} // ${phase} · R${state.revision}`;

  const locEl = $('location');
  if (!raid.active && canManage()) {
    locEl.replaceChildren(button(map.name, 'down', selectMap));
  } else {
    locEl.replaceChildren(el('span', 'loc-static', map.name));
  }

  // 1-click accept on "Лучшее пересечение" recommended map!
  const recWrap = $('map-recommend');
  const recId = raid.recommendedMap;
  if (!raid.active && canManage() && recId && recId !== raid.map && maps.has(recId)) {
    const recMap = maps.get(recId);
    recWrap.replaceChildren(button(`Пересечение → ${recMap.name}`, 'arrow', () => act('map', {value: recId}, {toast: `Карта: ${recMap.name}`}), 'rec-btn'));
  } else {
    recWrap.replaceChildren();
  }

  const controls = $('controls');
  controls.replaceChildren(undoButton());
  if (!raid.active) {
    controls.append(button(me.joined ? 'Пропускаю' : 'Иду', me.joined ? null : 'plus', () => act('join', {on: !me.joined}), me.joined ? '' : 'primary'));
    if (me.joined) controls.append(button(me.ready ? 'Готов' : 'Я готов', 'check', () => act('ready', {on: !me.ready}), me.ready ? 'checked' : ''));
    if (canManage() && members.length) controls.append(button('В рейд', 'arrow', launch, 'primary'));
  } else {
    if (me.joined) {
      const status = options(statuses, 'Мой статус', me.status);
      status.onchange = () => act('status', {value: status.value});
      controls.append(status);
    } else {
      controls.append(button('Влиться в рейд', 'plus', () => act('join', {on: true}, {toast: 'Вы в рейде'}), 'primary'));
    }
    if (canManage()) controls.append(button('Следующий', 'arrow', nextRaid));
  }

  // ---- LEFT TOP: ROSTER ----
  const roster = $('roster');
  roster.replaceChildren(
    heading('ОТРЯД', 'team', badge(`${members.length}/${state.players.length}`, 'brass')),
    row(
      button('Цель', 'target', () => edit('goal', 'Личная цель на рейд', me.goal)),
      button(`Ключи (${playerKeys(me).length})`, 'key', openKeysModal)
    )
  );
  for (const p of members) roster.append(memberCard(p));
  const bench = state.players.filter(p => !p.joined);
  if (bench.length) roster.append(small(`Вне рейда: ${bench.map(p => p.name).join(', ')}`));
  if (!me.joined && !raid.active) roster.append(text('Нажмите «Иду», чтобы участвовать в плане и выходах.', 'muted'));

  // ---- LEFT BOTTOM: LOOT NEEDS (WITH INLINE +1/-1 + 1-CLICK BATCH!) ----
  const supply = $('supply');
  supply.replaceChildren(
    heading('КОМУ ЧТО НУЖНО', 'loot',
      row(
        tool('Быстрый поиск «Брать?» (Ctrl+K)', 'search', () => openQuickSearch()),
        tool('Добавить предмет', 'plus', () => needForm())
      )
    )
  );

  const myFoundCount = (me.needs || []).reduce((acc, n) => acc + (n.found || 0), 0);
  if (myFoundCount > 0) {
    const hasFirPouch = !!me.modifierFlags?.firPouch;
    supply.append(el('div', 'batch-bar',
      button(`Вышел: зачесть (${myFoundCount})`, 'check', () => act('settle_all', {value: 'survived'}, {toast: 'Все находки зачтены'}), 'checked'),
      button(hasFirPouch ? 'Погиб (FIR-подсумок)' : 'Погиб: сбросить', 'skull',
        () => act('settle_all', {value: 'dead', on: hasFirPouch}, {toast: hasFirPouch ? 'Не-FIR сброшены, FIR в подсумке сохранены' : 'Находки сброшены'}), 'danger')
    ));
  }

  let hasNeeds = false;
  for (const p of state.players) {
    for (const n of p.needs || []) {
      hasNeeds = true;
      supply.append(needRow(n, p));
    }
  }
  if (!hasNeeds) supply.append(text('Список пуст. Добавьте нужные FIR-предметы для квестов и убежища.', 'muted'));

  // ---- RIGHT TOP: PLAN B ----
  const plan = $('plan');
  plan.replaceChildren(heading('ПЛАН Б', 'routes', badge('UNTAR S2', 'untar')));
  for (const line of state.plan || []) {
    const cls = line.startsWith('По отметкам всех:') ? 'step step-primary' : line.startsWith('План Б:') ? 'step step-backup' : 'step';
    plan.append(text(line, cls));
  }
  if (!raid.active) {
    const ready = members.filter(p => p.ready).length;
    plan.append(el('div', 'preflight',
      el('strong', '', `ГОТОВЫ ${ready} / ${members.length}`),
      text('Сверьте квесты, ключи, евро/рубли на автовыход и личные модификаторы.')
    ));
    plan.append(button('Выбрать задания', 'quest', openQuests, 'link'));
  } else if (me.joined) {
    plan.append(button(
      me.hostile ? 'ООН враждебна мне · снять' : 'ООН враждебна мне',
      'warn',
      () => act('hostile', {on: !me.hostile}),
      me.hostile ? 'danger' : 'untar-btn'
    ));
  }
  if (state.season) {
    const details = el('details', 'season', el('summary', '', 'Сводка сезона'), text(state.season));
    details.open = seasonOpen;
    details.ontoggle = () => { seasonOpen = details.open; };
    plan.append(details);
  }

  // ---- RIGHT BOTTOM: EXITS (WITH 1-CLICK PRESETS + MAP SYNC!) ----
  const exitsPanel = $('exits');
  exitsPanel.replaceChildren(
    heading('ВЫХОДЫ', 'exit', canManage() && tool('Добавить / поправить выход', 'plus', addExit)),
    renderExitPresets(raid.exits || [])
  );
  for (const exit of raid.exits || []) {
    exitsPanel.append(exitRow(exit, members));
  }
  if (!raid.exits?.length) exitsPanel.append(text('Выходы не указаны. Добавьте вручную.', 'muted'));

  switchPanel(panel);

  // Sync interactive map (extracts + GPS positions + pins)
  const posList = Object.values(state.positions || {}).map(pos => {
    const owner = state.players.find(p => p.id === pos.playerId);
    return {...pos, name: owner?.name || pos.playerId};
  });
  atlas.update(map, raid.pins || [], {
    exits: raid.exits || [],
    myExits: me.exits || [],
    positions: posList,
    meId: me.id,
  });
}

function openBatchExitsModal() {
  const exitsList = raid.exits || [];
  const openList = exitsList.filter(e => !e.closed);
  if (!openList.length) return notify('Нет открытых выходов для сверки.');
  const checks = new Map();
  const list = stack();
  for (const ex of openList) {
    const initialOn = !!(me.exits?.includes(ex.name));
    const cb = Object.assign(el('input'), {type: 'checkbox', checked: initialOn});
    checks.set(ex.name, {cb, initialOn});
    const kindTag = ex.kind === 'un' ? ' [ООН]' : ex.kind === 'car' ? ' [АВТО]' : ex.kind === 'solo' ? ' [СОЛО]' : '';
    list.append(el('label', 'checkbox', cb, `${ex.name}${kindTag}`));
  }
  const f = form('Применить пакетом (1 запрос)', () => {
    const batch = [];
    for (const [name, {cb, initialOn}] of checks.entries()) {
      if (cb.checked !== initialOn) batch.push({kind: 'confirm', value: name, on: cb.checked});
    }
    if (!batch.length) { modal.close(); return; }
    actBatch(batch, {toast: `Обновлено выходов: ${batch.length}`});
  }, small('Отметьте все выходы из вашего списка по O·O — отправим одним пакетом:'), list);
  show('БЫСТРАЯ СВЕРКА ВЫХОДОВ', f);
}

function renderExitPresets(exitsList) {
  if (!exitsList.length) return null;
  const openNormals = exitsList.filter(e => !e.closed && e.kind === 'normal').map(e => e.name);
  const sides = [...new Set(exitsList.map(e => e.side).filter(Boolean))];
  const bar = el('div', 'preset-row');
  bar.append(button('Пакетом ✓', 'list', openBatchExitsModal, 'ochre-btn'));
  if (openNormals.length) {
    bar.append(button('Все обычные', 'check', () => act('confirm_preset', {value: 'all_normal', on: true}, {toast: 'Обычные выходы отмечены'})));
  }
  for (const side of sides.slice(0, 3)) {
    const sideNames = exitsList.filter(e => !e.closed && e.side === side).map(e => e.name);
    if (sideNames.length) {
      bar.append(button(side, null, () => act('confirm_preset', {items: sideNames, on: true}, {toast: `Подтверждена сторона: ${side}`})));
    }
  }
  if (me.exits?.length) {
    bar.append(button('Сбросить мои', 'cross', () => act('confirm_preset', {value: 'clear', on: false})));
  }
  return bar.childElementCount ? bar : null;
}

function memberCard(p) {
  const status = raid.active ? statuses[p.status] : p.ready ? 'Готов' : 'Сбор';
  const color = raid.active ? ({dead: 'bad', run: 'caution', alive: 'good', out: 'good'})[p.status] : p.ready ? 'good' : '';
  const head = el('div', 'player',
    el('span', 'avatar', initial(p)),
    el('strong', '', p.name, me.id === p.id && small(' · я')),
    p.radioOnline && badge('GPS', 'good'),
    badge(status, color)
  );
  const node = el('article', 'entry', head);
  if (p.hostile) node.append(badge('ООН ВРАЖДЕБНА', 'bad'));
  const modTags = renderModifierTags(p);
  if (modTags) node.append(modTags);
  if (p.goal) node.append(text(p.goal));
  for (const id of p.tasks || []) {
    const g = guides.get(id);
    if (g) node.append(button(g.title, 'quest', () => guidePopup(g), 'link'));
  }
  const keys = playerKeys(p);
  if (keys.length) {
    node.append(el('div', 'chips', ...keys.map(k => el('span', 'chip', icon('key'), k))));
  }
  if (p.id === me.id && !p.goal && !p.tasks?.length) {
    node.append(button('+ Добавить задание', 'plus', openQuests, 'link'));
  }
  return node;
}

function addExit() {
  const name = input('', 56, 'Название выхода в игре');
  const kind = options(exitKinds, 'Тип выхода', 'normal');
  show('ДОБАВИТЬ ИЛИ ИЗМЕНИТЬ ВЫХОД',
    form('Сохранить для сезона', () => act('addExit', {value: name.value, extra: kind.value}),
      label('Название в игре', name),
      label('Тип выхода', kind),
      small('Изменение типа выхода сохранится в сезонных правках этой локации даже после «Следующий рейд».')
    )
  );
}

function exitRow(exit, members) {
  const value = exit.name;
  const [verdictLabel, color] = {yes: ['Сверен', 'good'], no: ['Не подходит', 'bad'], check: ['Проверить', 'caution']}[exit.verdict] || ['Проверить', 'caution'];
  const rowCls = ['entry', 'exit-entry'];
  if (exit.verdict === 'yes') rowCls.push('is-yes');
  else if (exit.verdict === 'no' || exit.closed) rowCls.push('is-no');
  else if (exit.kind === 'un') rowCls.push('is-un');
  if (highlightedExit === value) rowCls.push('highlighted');

  const titleBtn = button(value, null, () => atlas.focusExit(exit), 'link');
  const kindBadge = exit.kind === 'un' ? badge('ООН', 'untar') : exit.kind === 'solo' ? badge('СОЛО', 'caution') : exit.kind === 'car' ? badge('АВТО', 'brass') : null;
  const node = el('article', rowCls.join(' '),
    row(titleBtn, kindBadge, badge(verdictLabel, color)),
    small(`${exitKinds[exit.kind] || exit.kind} · ${exit.reason}${exit.note ? ' · ' + exit.note : ''}`)
  );
  node.dataset.exitRow = value;
  node.onmouseenter = () => atlas.highlightExit(value);
  node.onmouseleave = () => atlas.highlightExit('');

  const confirmed = members.filter(p => p.exits?.includes(value));
  if (confirmed.length) node.append(small('Подтвердили: ' + confirmed.map(p => p.name).join(', '), 'good'));

  const actions = row();
  if (!exit.closed) {
    const on = me.exits?.includes(value);
    actions.append(button(on ? 'Снять' : 'Есть у меня', 'check', () => act('confirm', {value, on: !on}), on ? 'checked' : ''));
  }
  if (canManage()) {
    const close = () => act('closeExit', {value, on: !exit.closed});
    const title = exit.closed ? 'Открыть' : exit.kind === 'car' ? 'Уехала' : 'Закрыть';
    actions.append(button(title, null, () => !exit.closed && confirmed.length
      ? confirmAction('Закрыть выход?', `«${value}» будет закрыт для всего отряда.`, close, 'Закрыть для всех', 'danger')
      : close(), exit.closed ? '' : 'danger'));
  }
  if (actions.childElementCount) node.append(actions);
  return node;
}

function pinInfo(pin) {
  const owner = state.players.find(p => p.id === pin.owner);
  const meta = [owner?.name || 'Боец', pin.kind && pinKinds[pin.kind], pin.floor && `Этаж: ${pin.floor}`].filter(Boolean).join(' · ');
  const actions = stack(button('Навести карту', 'target', () => { modal.close(); atlas.focus(pin); }));
  if (canManage() && (state.admin || pin.owner === me.id)) {
    actions.append(button('Снять метку', 'cross', () => act('unpin', {value: pin.id}), 'danger'));
  }
  show(pin.label, small(meta), actions);
}

const atlas = createAtlas({
  external,
  select: pinInfo,
  place: (x, y, floor) => canManage()
    ? edit('pin', 'Подпись метки для отряда', '', 64, floor ? {x, y, items: [floor]} : {x, y})
    : notify('Ставить метки могут участники рейда.'),
  list: () => show('МЕТКИ ОТРЯДА', ...(raid.pins || []).map((p, i) => button(`${i + 1} · ${p.label}`, 'pin', () => pinInfo(p)))),
  selectExit: ex => {
    if (ex.closed) {
      if (canManage()) act('closeExit', {value: ex.name, on: false}, {toast: `Открыт: ${ex.name}`});
      else notify(`${ex.name}: закрыт отрядом`);
      return;
    }
    const on = me.exits?.includes(ex.name);
    act('confirm', {value: ex.name, on: !on}, {toast: on ? `Снято: ${ex.name}` : `Подтверждено: ${ex.name}`});
  },
  hoverExit: name => {
    highlightedExit = name;
    for (const node of document.querySelectorAll('[data-exit-row]')) {
      node.classList.toggle('highlighted', Boolean(name && node.dataset.exitRow === name));
    }
  }
});

// ================= LOOT NEEDS (INLINE +1 / -1 ZERO-MODAL!) =================
function needForm(n, suggestion = '', defaultFir = true) {
  const item = input(n?.item ?? suggestion, 64, 'Например: Салева, Газоанализатор, Болты');
  item.readOnly = !!n;
  const count = countInput(n?.count ?? 1, 1, 99);
  const fir = Object.assign(el('input'), {type: 'checkbox', checked: n ? !!n.fir : defaultFir});
  const f = form('Сохранить', () => act('need', {value: item.value, count: count.valueAsNumber, on: fir.checked}),
    label('Предмет', item),
    label('Сколько ещё нужно', count),
    el('label', 'checkbox', fir, 'Нужна галка «Найдено в рейде» (FIR)')
  );
  if (n) f.append(button('Убрать из списка', 'cross', () => act('need', {value: n.item, count: 0}), 'danger'));
  else f.append(small('Если предмет уже есть в списке, остаток обновится.'));
  show('МОЙ СПИСОК ЛУТА', f);
}

function changeLoot(n, settle) {
  const count = countInput(settle ? (n.found || 1) : Math.min(n.count, n.found + 1), 0, n.count);
  const hint = settle
    ? 'Проверьте в схроне FIR и зачёт. Указанное число спишем из остатка. 0 — сбросить отметку находки.'
    : 'Временная отметка «в рюкзаке». Не уменьшает остаток до разбора после рейда.';
  show(n.item,
    form(settle ? 'Зачесть вынос' : 'Сохранить', () => act(settle ? 'settle' : 'found', {value: n.item, count: count.valueAsNumber}),
      text(`Осталось ${n.count} · в руках ${n.found}${n.fir ? ' · FIR' : ''}`, 'mono'),
      label(settle ? 'Сколько вынесли и засчитать' : 'Сколько сейчас с собой', count),
      small(hint)
    )
  );
}

function needRow(n, p) {
  const top = el('div', 'need-top',
    el('span', 'need-title', n.item, ' ', el('span', 'need-qty', `×${n.count}`)),
    row(n.fir && badge('FIR', 'caution'), n.found > 0 && badge(`+${n.found}`, 'good'))
  );
  const sub = el('div', 'need-sub',
    small(`${p.name}${p.joined ? '' : ' · вне рейда'}${n.source ? ` · ${n.source}` : ''}`)
  );

  if (p.id === me.id) {
    // ZERO-MODAL inline +1 / -1 + 1-click settle!
    const step = el('div', 'qty-step');
    const dec = button('−1', null, () => act('found', {value: n.item, count: Math.max(0, n.found - 1)}), '');
    dec.disabled = n.found <= 0;
    const inc = button('+1', null, () => act('found', {value: n.item, count: Math.min(n.count, n.found + 1)}), 'checked');
    inc.disabled = n.found >= n.count;
    step.append(dec, inc);
    if (n.found > 0) {
      step.append(button(`Зачесть ${n.found}`, null, () => act('settle', {value: n.item, count: n.found}, {toast: `Зачтено: ${n.item} ×${n.found}`}), 'ochre-btn'));
    } else {
      step.append(tool('Зачесть вручную', 'check', () => changeLoot(n, true)));
    }
    step.append(tool('Изменить предмет', 'edit', () => needForm(n)));
    sub.append(step);
  }
  return el('article', 'need-row', top, sub);
}

// ================= PERSONAL TAB ("ЗАДАЧИ") =================
function renderPersonal() {
  const active = me.tasks || [], done = me.done || [];
  const keys = playerKeys(me);
  const modTags = renderModifierTags(me);

  const objectives = el('section', 'panel',
    heading('ЦЕЛЬ, КЛЮЧИ И ПЕРКИ', 'target'),
    text(me.goal || 'Цель не указана'),
    keys.length
      ? el('div', 'chips', ...keys.map(k => el('span', 'chip', icon('key'), k)))
      : small('Ключи не указаны'),
    modTags || small('Модификаторы UNTAR не настроены (0 / 56)'),
    row(
      button('Цель', 'target', () => edit('goal', 'Личная цель', me.goal)),
      button('Ключи', 'key', openKeysModal),
      button('Модификаторы UNTAR', 'sliders', openModifiersBuilder, 'untar-btn'),
      button('EFT-Radio', 'radio', openRadioPairing),
      button('TarkovTracker', 'refresh', openTrackerSync)
    )
  );

  const quests = el('section', 'panel',
    heading('В РАБОТЕ', 'quest', badge(active.length, 'brass')),
    button('+ Выбрать задания из справочника', 'plus', openQuests, 'link')
  );
  for (const id of active) if (guides.has(id)) quests.append(personalQuestRow(guides.get(id), false));

  const finished = el('section', 'panel', heading('ВЫПОЛНЕНО', 'check', badge(done.length, 'good')));
  for (const id of done) if (guides.has(id)) finished.append(personalQuestRow(guides.get(id), true));

  const loot = el('section', 'panel',
    heading('МОЙ ЛУТ', 'loot', tool('Добавить предмет', 'plus', () => needForm())),
    small('«+1» отмечает находку в рейде без модалок. После выхода жмите «Вышел: зачесть».')
  );
  const myFoundCount = (me.needs || []).reduce((acc, n) => acc + (n.found || 0), 0);
  if (myFoundCount > 0) {
    const hasFirPouch = !!me.modifierFlags?.firPouch;
    loot.append(el('div', 'batch-bar',
      button(`Вышел: зачесть всё (${myFoundCount})`, 'check', () => act('settle_all', {value: 'survived'}, {toast: 'Все находки зачтены'}), 'checked'),
      button(hasFirPouch ? 'Погиб (сохранить FIR-подсумок)' : 'Погиб: сбросить все находки', 'skull',
        () => act('settle_all', {value: 'dead', on: hasFirPouch}), 'danger')
    ));
  }
  for (const n of me.needs || []) loot.append(needRow(n, me));
  loot.append(button('+ Добавить предмет', 'plus', () => needForm(), 'link'));

  $('personal').replaceChildren(
    el('div', 'kicker', `ЛИЧНОЕ ДЕЛО // ${me.name}`),
    el('div', 'heading', el('h1', '', 'МОИ ЗАДАЧИ И ПРОФИЛЬ'), undoButton()),
    el('div', 'columns', stack(objectives, quests, finished), loot)
  );
}

// 1-click Done button right on the row (no need to expand accordion first!)
function personalQuestRow(g, isDone) {
  const quickBtn = isDone
    ? button('Вернуть', 'back', () => act('done', {value: g.id, on: false}))
    : button('Сдал', 'check', () => act('done', {value: g.id, on: true}, {toast: `Сдано: ${g.title}`}), 'checked');
  const mapName = maps.get(g.map)?.name;
  const subParts = [g.trader, mapName, g.minLevel ? `ур. ${g.minLevel}` : ''].filter(Boolean).join(' · ');
  const infoBtn = button(g.title, 'quest', () => guidePopup(g), 'link');
  return el('article', 'entry',
    row(infoBtn, quickBtn),
    subParts && small(subParts)
  );
}

// ================= QUESTS, BUNDLES & REFERENCE =================
function guideActions(g) {
  const actions = row(external(g.url));
  if (g.kind === 'quest') {
    const value = g.id, active = me.tasks?.includes(value), done = me.done?.includes(value);
    const hasBundle = (g.needs?.length || 0) > 0 || (g.keys?.length || 0) > 0;
    if (!done && !active && hasBundle) {
      actions.append(button('Взять + лут/ключи', 'plus', () => act('add_quest_bundle', {value, on: true}, {toast: `Взято с лутом/ключами: ${g.title}`}), 'primary'));
    }
    if (!done) {
      actions.append(button(active ? 'Убрать' : 'В работу', active ? 'minus' : 'plus', () => act('task', {value, on: !active})));
    }
    if (active && hasBundle) {
      actions.append(button('+ Лут/ключи квеста', 'loot', () => act('add_quest_bundle', {value, on: true}, {toast: 'Лут и ключи квеста добавлены'}), 'ochre-btn'));
    }
    actions.append(button(done ? 'Вернуть в работу' : 'Выполнено', done ? 'back' : 'check', () => act('done', {value, on: !done}), active ? 'checked' : ''));
  }
  return actions;
}

function guidePopup(g) {
  const parts = [text(g.text, 'prose')];
  if (g.keys?.length) {
    parts.push(el('div', 'chips', ...g.keys.map(k => el('span', 'chip', icon('key'), k))));
  }
  if (g.needs?.length) {
    parts.push(small('Нужный лут: ' + g.needs.map(n => `${n.item} ×${n.count}${n.fir ? ' (FIR)' : ''}`).join(', ')));
  }
  parts.push(guideActions(g));
  show(g.title, ...parts);
}

const opened = new Set();
function guideRow(g) {
  const status = me.tasks?.includes(g.id) ? 'В работе' : me.done?.includes(g.id) ? 'Выполнено' : '';
  const meta = [guideKinds[g.kind], g.trader, maps.get(g.map)?.name, g.minLevel ? `ур. ${g.minLevel}` : ''].filter(Boolean).join(' · ');
  const summary = el('summary', '',
    el('strong', '', g.title),
    status && badge(status, 'good'),
    small(meta)
  );
  const d = el('details', 'entry', summary);
  function fill() {
    if (d.childElementCount === 1) {
      d.append(text(g.text, 'prose'));
      if (g.keys?.length) d.append(el('div', 'chips', ...g.keys.map(k => el('span', 'chip', icon('key'), k))));
      if (g.needs?.length) d.append(small('Лут квеста: ' + g.needs.map(n => `${n.item} ×${n.count}${n.fir ? ' (FIR)' : ''}`).join(', ')));
      d.append(guideActions(g));
    }
  }
  if (opened.has(g.id)) { d.open = true; fill(); }
  d.ontoggle = () => {
    if (d.open) { opened.add(g.id); fill(); }
    else opened.delete(g.id);
  };
  return d;
}

const kindFilter = $('kind-filter'), whereFilter = $('where-filter'), traderFilter = $('trader-filter');
function initFilters() {
  kindFilter.replaceChildren(new Option('Все разделы', ''));
  whereFilter.replaceChildren(new Option('Все локации', ''));
  traderFilter.replaceChildren(new Option('Все торговцы', ''));
  for (const [kind, name] of Object.entries(guideKinds)) {
    if (catalog.guides?.some(g => g.kind === kind)) kindFilter.add(new Option(name, kind));
  }
  for (const m of catalog.maps || []) whereFilter.add(new Option(m.name, m.id));
  const traders = [...new Set((catalog.guides || []).map(g => g.trader).filter(Boolean))].sort();
  if (traders.length) {
    traderFilter.hidden = false;
    for (const t of traders) traderFilter.add(new Option(t, t));
  } else {
    traderFilter.hidden = true;
  }
  kindFilter.onchange = whereFilter.onchange = traderFilter.onchange = renderGuides;
}

function renderGuides() {
  $('catalog-season').textContent = state.season;
  for (const result of $('matches').querySelectorAll('[data-guide]')) {
    const g = guides.get(result.dataset.guide);
    if (g) result.lastElementChild.replaceWith(guideActions(g));
  }
  const rows = [];
  for (const g of guides.values()) {
    if (kindFilter.value && g.kind !== kindFilter.value) continue;
    if (whereFilter.value && g.map !== whereFilter.value) continue;
    if (traderFilter.value && g.trader !== traderFilter.value) continue;
    rows.push(g);
  }
  const container = $('guides');
  container.replaceChildren(heading('ГАЙДЫ И ЗАДАНИЯ', 'book', badge(rows.length, 'brass')));
  if (!rows.length) container.append(text('По выбранному фильтру записей нет.', 'muted'));
  let offset = 0;
  function more() {
    const group = rows.slice(offset, offset + 40);
    offset += group.length;
    container.append(...group.map(guideRow));
    if (offset < rows.length) {
      const next = button(`Показать ещё (${rows.length - offset})`, 'down', () => { next.remove(); more(); });
      container.append(next);
    }
  }
  more();
}

// Cultist Circle 350k / 400k Calculator in Reference
$('toggle-cultist').onclick = async () => {
  const box = $('cultist-box');
  box.hidden = !box.hidden;
  if (box.hidden) return;
  if (!cultistCache) {
    box.replaceChildren(text('Загружаем пороги Круга культистов…', 'muted'));
    try {
      cultistCache = await api('cultist');
    } catch {
      cultistCache = {
        threshold350k: 350001,
        threshold400k: 400000,
        notes: [
          'Базовая стоимость (Base Value, не цена Барахолки) ≥ 350 001 ₽ → шанс на редкий лут (таймер 14ч).',
          'Базовая стоимость ≥ 400 000 ₽ → 25% шанс получить таймер 6ч с недостающими FIR-предметами для активных квестов/убежища!',
        ],
        candidates: [],
      };
    }
  }
  const c = cultistCache;
  const valInput = countInput(400000, 0, 5000000);
  const verdict = el('div', 'callout olive');
  function evalSacrifice() {
    const v = valInput.valueAsNumber || 0;
    if (v >= (c.threshold400k || 400000)) {
      verdict.className = 'callout olive';
      verdict.textContent = `≥ ${c.threshold400k || 400000} ₽: АКТИВЕН ПОРОГ 6Ч (25% шанс квестовых/убежищных FIR предметов) + 14Ч редкий пул.`;
    } else if (v >= (c.threshold350k || 350001)) {
      verdict.className = 'callout ochre';
      verdict.textContent = `≥ ${c.threshold350k || 350001} ₽: порог 14ч (высокоценный лут), до 6ч квестового пула не хватает ${(c.threshold400k || 400000) - v} ₽ базовой стоимости.`;
    } else {
      verdict.className = 'callout rust';
      verdict.textContent = `Ниже порога 350 001 ₽: обычный возврат. Не хватает ${(c.threshold350k || 350001) - v} ₽ (или ${(c.threshold400k || 400000) - v} ₽ до 400k).`;
    }
  }
  valInput.oninput = evalSacrifice;
  evalSacrifice();

  const candNodes = (c.candidates || []).slice(0, 12).map(it => el('div', 'cultist-card',
    el('strong', '', it.title),
    small([it.baseValue ? `Base: ${it.baseValue.toLocaleString('ru-RU')} ₽` : '', it.price || ''].filter(Boolean).join(' · '), 'mono'),
    external(it.url, 'Tarkov.dev')
  ));

  box.replaceChildren(
    heading('КРУГ КУЛЬТИСТОВ // КАЛЬКУЛЯТОР 350K / 400K', 'circle', badge('BASE VALUE', 'brass')),
    ...(c.notes || []).map(n => small(n)),
    label('Суммарная базовая стоимость 5 предметов (₽)', valInput),
    verdict,
    candNodes.length ? el('div', 'cultist-grid', ...candNodes) : null
  );
};

const query = $('lookup').querySelector('input');
let searchID = 0;
function clearSearch() {
  searchID++;
  query.value = '';
  $('matches').replaceChildren();
}
function openSearch() {
  clearSearch();
  kindFilter.value = whereFilter.value = traderFilter.value = '';
  navigate('reference');
  query.focus();
}
function openQuests() {
  clearSearch();
  kindFilter.value = 'quest';
  whereFilter.value = traderFilter.value = '';
  navigate('reference');
}
query.oninput = () => { if (!query.value) clearSearch(); };
$('lookup').onsubmit = async e => {
  e.preventDefault();
  const term = query.value.trim();
  if (!term) return;
  const token = ++searchID, results = $('matches');
  results.replaceChildren(text('Поиск…', 'muted'));
  try {
    const hits = await api(`search?q=${encodeURIComponent(term)}`);
    if (token !== searchID) return;
    results.replaceChildren(heading(`ПОИСК: ${term}`, 'search', tool('Очистить', 'cross', clearSearch)));
    if (term.length <= 64) results.append(button('+ Добавить в мой лут', 'plus', () => needForm(null, term), 'link'));
    if (!hits?.length) results.append(text('Ничего не найдено. Проверьте название.', 'muted'));
    for (const hit of hits || []) {
      const guide = catalog.guides?.find(g => g.title === hit.title && g.url === hit.url);
      const result = el('article', 'panel', el('h3', '', hit.title), text(hit.text, 'prose'), guide ? guideActions(guide) : external(hit.url));
      if (guide) result.dataset.guide = guide.id;
      results.append(result);
    }
  } catch (err) {
    if (token === searchID) results.replaceChildren(text(err.message, 'error'));
  }
};

$('local-search').onclick = openSearch;
$('ask').onsubmit = async e => {
  e.preventDefault();
  const submit = e.target.querySelector('button[type="submit"]'), question = e.target.querySelector('textarea').value.trim();
  if (!question) return;
  submit.disabled = true;
  $('answer').textContent = 'Передаём запрос по радиоканалу…';
  try {
    const {answer} = await api('ask', {query: question});
    $('answer').replaceChildren(el('strong', '', question), text(answer, 'prose'));
  } catch (err) {
    $('answer').replaceChildren(text(err.message, 'error'));
  } finally {
    submit.disabled = false;
  }
};

boot();
