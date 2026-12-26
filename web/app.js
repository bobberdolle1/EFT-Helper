import {createAtlas} from './map.js';
import {createArsenal} from './arsenal.js';
import {openStash} from './stash.js';

const $ = id => document.getElementById(id);
const modal = $('modal');
const quickSearch = $('quick-search');

const statuses = {alive: 'Жив', dead: 'Погиб', out: 'Вышел', run: 'Пробежка'};
const exitKinds = {normal: 'Обычный', car: 'Машина', un: 'ООН / UNTAR', solo: 'Соло'};
const pinKinds = {rally: 'Сбор', enemy: 'Контакт / ЧВК', loot: 'Лут / Квест', quest: 'Задача', note: 'Заметка'};
const guideKinds = {quest: 'Задания', build: 'Сборки', ammo: 'Патроны', tip: 'Советы', hideout: 'Убежище', map: 'Карты'};
const pages = ['raid', 'personal', 'arsenal', 'reference', 'assistant'];
const arsenalRoute = () => /^#arsenal(?:\?|$)/.test(location.hash);
let arsenal;

let state, me, raid, catalog, guides, maps, pendingSync, pollTimer, toastTimer, statusTimer;
let page = 'raid', panel = 'plan', changing = false;
let botUsername = 'efthelper_bot';
let modifiersCatalog = null;
let cultistCache = null;
let statusCache = null;
let seasonOpen = false;
let highlightedExit = '';
let draft;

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
  const opts = nodes.at(-1)?.__modalOpts ? nodes.pop().__modalOpts : {};
  draft = {raid: raid.number, map: raid.map, revision: state.revision, season: state.seasonId};
  modal.classList.toggle('wide', !!opts.wide);
  $('modal-title').textContent = title;
  $('modal-drift').hidden = true;
  $('contents').replaceChildren(...nodes.filter(Boolean));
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
    draft = null;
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

function act(kind, details = {}, opts = {}) {
  return actBatch([{kind, ...details}], opts);
}

async function actBatch(actions, opts = {}) {
  if (!actions.length) return;
  if (changing) return fail(new Error('Дождитесь завершения предыдущего действия.'));
  const source = modal.open ? draft : null;
  if (source && (source.season !== state.seasonId || source.map !== raid.map || source.raid !== raid.number)) {
    return fail(new Error('Карта или рейд изменились. Откройте действие заново.'));
  }
  changing = true;
  const stamped = actions.map(a => ({raid: raid.number, revision: source?.revision ?? state.revision, ...a}));
  try {
    const result = stamped.length === 1 ? await api('action', stamped[0]) : await api('actions', {actions: stamped});
    if (source && source === draft && !opts.keepModal && !source.refresh) modal.close();
    if (result) apply(result);
    if (result && source && source === draft) source.refresh?.();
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

function apply(next) {
  if (!next) return;
  if (state && next.me !== state.me) { location.reload(); return; }
  if (state && next.revision < state.revision && next.seasonId === state.seasonId) return;
  const unchanged = state &&
    next.revision === state.revision &&
    next.ai === state.ai &&
    next.season === state.season &&
    next.seasonId === state.seasonId &&
    next.hasMultiInvite === state.hasMultiInvite &&
    next.admin === state.admin &&
    next.players.every((p, i) => p.radioOnline === state.players[i]?.radioOnline && p.radioVersion === state.players[i]?.radioVersion &&
      p.radioAuto === state.players[i]?.radioAuto && p.trackerLinked === state.players[i]?.trackerLinked) &&
    JSON.stringify(next.positions) === JSON.stringify(state.positions) &&
    JSON.stringify(next.route) === JSON.stringify(state.route);
  if (unchanged) return;

  // NEVER close an open modal or wipe user-typed draft on teammate background updates!
  if (modal.open && !changing && state && next.revision !== state.revision) {
    $('modal-drift').hidden = false;
  }

  const refresh = state && (state.season !== next.season || state.seasonId !== next.seasonId);
  const finished = state && next.after?.length && next.after[0] !== state.after?.[0];
  const refreshLoot = quickSearch.open && state && next.revision !== state.revision &&
    (next.players.length !== state.players.length || next.players.some((p, i) => {
      const old = state.players[i];
      return p.id !== old.id || p.name !== old.name || p.modifierFlags?.firPouch !== old.modifierFlags?.firPouch ||
        JSON.stringify(p.needs) !== JSON.stringify(old.needs) ||
        (p.id === next.me && JSON.stringify(p.tasks) !== JSON.stringify(old.tasks));
    }));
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
  if (finished && !modal.open) notify(next.after[0]);
  if (refreshLoot && $('qs-input').value.trim().length >= 2) runQuickSearch($('qs-input').value);
}

function indexCatalog() {
  maps = new Map((catalog.maps || []).map(m => [m.id, m]));
  modifiersCatalog = cultistCache = null;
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
    if (['ok', 'stable', 'online', '0'].includes(raw)) {
      lbl.textContent = 'BSG OK';
    } else if (['updating', 'maintenance', 'warn', 'unstable', '1', '2'].includes(raw)) {
      dot.classList.add('warn');
      lbl.textContent = raw === 'unstable' || raw === '2' ? 'BSG !' : 'Обновление';
    } else if (['offline', 'down', 'error', '3'].includes(raw)) {
      dot.classList.add('bad');
      lbl.textContent = 'BSG недоступен';
    } else {
      dot.classList.add('off');
      lbl.textContent = 'EFT';
    }
    $('bsg-status').title = `${st.bsgMessage || 'Статус BSG'} · Каталог: ${st.catalogMode || 'local'} (${st.catalogRows || 0})`;
  } catch {
    statusCache = null;
    $('bsg-dot').className = 'dot off';
    $('bsg-label').textContent = 'BSG ?';
    $('bsg-status').title = 'Статус временно недоступен';
  }
}

$('bsg-status').onclick = async () => {
  await refreshBsgStatus();
  const st = statusCache || {};
  const lines = stack(
    el('div', 'callout ' + (st.bsgStatus === 'online' ? 'olive' : 'ochre'),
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
      text('Нет связи с помощником. Карты, задания и справочник работают без ИИ.'),
      row(
        button('Быстрый поиск «Брать?»', 'search', () => { modal.close(); openQuickSearch(); }, 'primary'),
        button('Открыть вкладку ИИ', 'radio', () => { modal.close(); navigate('assistant'); })
      )
    );
  }
};

let telegramLogin = false;
let approval;
function loginError(message) {
  $('login-error').textContent = message;
  $('login-error').hidden = !message;
}
function showCodeEntry(visible) {
  $('code-entry').hidden = !visible;
  $('auth').elements.code.disabled = !visible;
  $('toggle-code').setAttribute('aria-expanded', String(visible));
  $('toggle-code').textContent = visible ? 'Скрыть ввод кода' : 'Ввести код или приглашение';
}
$('toggle-code').onclick = () => {
  showCodeEntry($('code-entry').hidden);
  if (!$('code-entry').hidden) $('auth').elements.code.focus();
};

function stopApproval(message = '') {
  clearTimeout(approval?.timer);
  clearInterval(approval?.clock);
  approval = null;
  $('tg-qr').removeAttribute('src');
  $('tg-approve').removeAttribute('href');
  $('tg-pending').hidden = true;
  $('tg-entry').hidden = !telegramLogin;
  $('auth-options').hidden = false;
  loginError(message);
}
async function checkApproval(request) {
  if (approval !== request || request.polling || request.cancelling) return;
  clearTimeout(request.timer);
  request.polling = true;
  try {
    const reply = await api('auth/browser/status', {}, AbortSignal.timeout(7000));
    if (approval !== request) return;
    if (request.cancelling) return;
    if (reply.status === 'approved') {
      stopApproval();
      await start(reply.state).catch(bootError);
      return;
    }
    if (reply.status !== 'pending') {
      stopApproval(reply.status === 'denied' ? 'Вход отклонён в Telegram.' : 'Срок входа истёк. Запросите новый QR.');
      return;
    }
    $('tg-wait').textContent = 'Ждём подтверждения…';
  } catch (err) {
    if (approval !== request) return;
    if (err.status) return stopApproval(err.message);
    $('tg-wait').textContent = 'Восстанавливаем связь…';
  } finally {
    request.polling = false;
  }
  request.timer = setTimeout(() => checkApproval(request), document.hidden ? 5000 : 1600);
}
document.addEventListener('visibilitychange', () => {
  if (approval && !document.hidden) checkApproval(approval);
});

$('tg-start').onclick = async () => {
  const button = $('tg-start');
  button.disabled = true;
  $('auth-options').hidden = true;
  loginError('');
  try {
    const challenge = await api('auth/browser/start', {}, AbortSignal.timeout(10000));
    const request = approval = {until: Date.now() + challenge.expiresIn * 1000};
    $('tg-number').textContent = challenge.check;
    $('tg-qr').src = challenge.qr;
    $('tg-approve').href = challenge.url;
    $('tg-entry').hidden = true;
    $('tg-pending').hidden = false;
    $('tg-wait').textContent = 'Ждём подтверждения…';
    const tick = () => {
      const t = Math.ceil((request.until - Date.now()) / 1000);
      if (t <= 0) return stopApproval('Срок входа истёк. Запросите новый QR.');
      $('tg-ttl').textContent = `${Math.floor(t / 60)}:${String(t % 60).padStart(2, '0')}`;
    };
    request.clock = setInterval(tick, 1000);
    tick();
    request.timer = setTimeout(() => checkApproval(request), 1600);
    $('tg-approve').focus();
  } catch (err) {
    stopApproval(err.message);
  } finally {
    button.disabled = false;
  }
};
$('tg-cancel').onclick = async () => {
  const button = $('tg-cancel');
  const current = approval;
  current.cancelling = true;
  clearTimeout(current.timer);
  button.disabled = true;
  try {
    await api('auth/browser/cancel', {}, AbortSignal.timeout(7000));
    if (current === approval) stopApproval();
  } catch (err) {
    if (current === approval) {
      current.cancelling = false;
      loginError(err.message);
      checkApproval(current);
    }
  } finally {
    button.disabled = false;
  }
};
async function start(next) {
  $('boot').hidden = $('login').hidden = true;
  if (!next) {
    $('login').hidden = false;
    const link = $('bot-link');
    link.href = botLink('web');
    link.textContent = '@' + botUsername;
    $('tg-entry').hidden = $('bot-note').hidden = $('toggle-code').hidden = !telegramLogin;
    showCodeEntry(!telegramLogin);
    return;
  }
  catalog = await api('catalog');
  if (!catalog) return start(null);
  indexCatalog();
  initFilters();
  $('app').hidden = false;
  if (arsenalRoute()) page = 'arsenal';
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
    // Telegram provides signed initData in the fragment, even without the SDK.
    // Remove credentials before any request, including when a session exists.
    const url = new URL(location.href);
    const prefix = arsenalRoute() ? 'arsenal?' : '';
    const hash = new URLSearchParams(url.hash.slice(1 + prefix.length));
    const tgInit = window.Telegram?.WebApp?.initData || hash.get('tgWebAppData');
    const magicCode = (hash.get('code') || url.searchParams.get('code'))?.trim();
    if (magicCode || tgInit) {
      url.searchParams.delete('code');
      hash.delete('code');
      hash.delete('tgWebAppData');
      url.hash = prefix + hash.toString();
      history.replaceState(null, '', url);
    }
    const info = await api('me');
    if (info?.botUsername) botUsername = info.botUsername;
    telegramLogin = !!info?.telegramMiniApp && !!info?.botUsername;
    if (info?.authenticated && info.state) {
      await start(info.state);
      return;
    }

    if (magicCode) {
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

    if (tgInit && telegramLogin) {
      try {
        window.Telegram?.WebApp?.ready?.();
        window.Telegram?.WebApp?.expand?.();
        const result = await api('auth/telegram', {initData: tgInit});
        if (result) {
          await start(result);
          return;
        }
      } catch (err) {
        await start(null);
        loginError(err.message || 'Откройте приглашение командира в Telegram.');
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
  if (approval || f.elements.code.disabled) return;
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
function navigate(next, route) {
  if (next !== 'arsenal' && arsenalRoute()) history.replaceState(null, '', location.pathname + location.search);
  page = next;
  render(route);
  window.scrollTo(0, 0);
}
window.addEventListener('hashchange', () => {
  if (state && arsenalRoute()) navigate('arsenal', location.hash);
});
function render(route) {
  if (!state) return;
  updateAiChrome();
  for (const name of pages) $(name).hidden = page !== name;
  document.querySelectorAll('[data-page]').forEach(b => b.setAttribute('aria-current', b.dataset.page === page ? 'page' : 'false'));
  if (page === 'raid') renderRaid();
  if (page === 'personal') renderPersonal();
  if (page === 'arsenal') {
    arsenal ??= createArsenal($('arsenal'), state.me, {
      api, el, icon, button, tool, options, label, badge, row, small, text, external, notify, show, copyCode,
    });
    arsenal.open(maps, raid.map, state.seasonId, route);
  }
  if (page === 'reference') renderGuides();
  if (page === 'assistant') {
    $('ai-status').textContent = state.ai
      ? 'Количество для сдачи берём из карточки задания. Остальные вопросы получит Codex или резервный сервис. Не отправляйте пароли и коды.'
      : 'ИИ отключён. Можно уточнить сдачу по названию задания, например: «Сколько аптечек сдать по Дефициту?»';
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

let qsToken = 0, qsTimer;
function openQuickSearch(prefill = '') {
  if (!state) return;
  if (!quickSearch.open) quickSearch.showModal();
  const inp = $('qs-input');
  if (prefill) inp.value = prefill;
  inp.focus();
  inp.select();
  const totalNeeds = state.players.reduce((acc, p) => acc + (p.needs?.length || 0), 0);
  $('qs-squad-hint').textContent = `Активных нужд отряда: ${totalNeeds} · Введите название предмета, патрона или квеста (RU/EN).`;
  if (inp.value) runQuickSearch(inp.value);
}
async function runQuickSearch(term) {
  const q = term.trim();
  const box = $('qs-results');
  clearTimeout(qsTimer);
  const tok = ++qsToken;
  if (!q) { box.replaceChildren(); return; }
  box.replaceChildren(text('Поиск по отряду и каталогу…', 'muted'));
  try {
    const hits = await api(`search?q=${encodeURIComponent(q)}`);
    if (tok !== qsToken) return;
    box.replaceChildren();
    const wanted = hits?.filter(hit => !hit.url && hit.title.includes(' → ')) || [];
    $('qs-squad-hint').textContent = wanted.length
      ? 'Нужно отряду. Проверьте количество и отметку FIR.'
      : 'В списках отряда совпадений нет. Проверьте квесты и убежище.';
    if (q.length <= 64) box.append(button('Добавить в мой список', 'plus', () => { quickSearch.close(); needForm(null, q); }, 'link'));
    if (!hits?.length) {
      box.append(text('Совпадений нет. Попробуйте короткое название или EN.', 'muted'));
      return;
    }
    for (const hit of hits.slice(0, 12)) {
      const guide = catalog.guides?.find(g => g.title === hit.title && g.url === hit.url);
      const isSquadNeed = wanted.includes(hit);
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
$('qs-input').oninput = e => {
  const q = e.target.value.trim();
  clearTimeout(qsTimer);
  qsToken++;
  $('qs-results').replaceChildren();
  $('qs-squad-hint').textContent = q.length < 2 ? 'Введите хотя бы два символа.' : '';
  if (q.length >= 2) qsTimer = setTimeout(() => runQuickSearch(q), 230);
};
quickSearch.onclose = () => { clearTimeout(qsTimer); qsToken++; };
$('qs-form').onsubmit = e => { e.preventDefault(); runQuickSearch($('qs-input').value); };
document.addEventListener('keydown', e => {
  if (e.key === 'Escape' && quickSearch.open) {
    e.preventDefault();
    quickSearch.close();
    return;
  }
  if ((e.ctrlKey || e.metaKey) && (e.code === 'KeyK' || e.key.toLowerCase() === 'k')) {
    if (!state || modal.open) return;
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
    const origin = res.portalUrl?.startsWith('https://') ? res.portalUrl : location.origin;
    const magicUrl = `${origin}/#code=${encodeURIComponent(code)}`;
    const nodes = [
      el('div', 'callout ' + (multi ? 'ochre' : 'untar'),
        kind === 'pair'
          ? 'Одноразовый вход на другом устройстве. Никому не передавайте ссылку. Действует 10 минут.'
          : multi ? 'Ссылка для своих на 7 дней. Каждый, у кого она есть, сможет войти в отряд.'
            : 'Приглашение для одного бойца на 10 минут. Отправьте только одну из ссылок.'),
      kind === 'invite' && copyCode('Пригласить через Telegram', botLink(code)),
      copyCode(kind === 'invite' ? 'Ссылка без Telegram' : 'Копировать ссылку входа', magicUrl),
      el('details', '', el('summary', '', 'Ввести код вручную'), copyCode('Копировать код', code)),
    ];
    if (kind === 'invite' && multi && state.admin) {
      nodes.push(revokeInvitesButton());
    }
    show(kind === 'pair' ? 'ЛИЧНЫЙ КОД ВХОДА' : (multi ? 'ОБЩИЙ ИНВАЙТ ОТРЯДА' : 'ПРИГЛАШЕНИЕ БОЙЦА'), ...nodes);
  } catch (err) { fail(err); }
}

function revokeInvitesButton() {
  return button('Отозвать все приглашения', 'cross', () => confirmAction('Отозвать приглашения?',
    'Все неиспользованные приглашения и общие ссылки перестанут работать. Состав отряда не изменится.', async () => {
      try {
        await api('invite', undefined, undefined, 'DELETE');
        modal.close();
        notify('Приглашения отозваны');
        apply(await api('state'));
      } catch (err) { fail(err); }
    }, 'Отозвать', 'danger'), 'danger');
}

function openRadioPairing() {
  const download = () => external('https://github.com/bobberdolle1/EFT-Helper/releases/latest/download/eft-radio-windows.zip', 'Скачать рацию для Windows');
  const pair = async () => {
    try {
      const {token, portalUrl} = await api('radio/token', {});
      const url = new URL(portalUrl || location.origin);
      if (!['http:', 'https:'].includes(url.protocol)) throw new Error('Проверьте адрес портала');
      const useMenu = url.origin === 'https://eft.blackwellhub.xyz';
      const cmd = `powershell -NoProfile -ExecutionPolicy Bypass -File .\\bridge.ps1 -PortalUrl '${url.origin}'`;
      show('ПОДКЛЮЧЕНИЕ РАЦИИ',
        download(),
        text('1. Закройте EFT и распакуйте ZIP. ' + (useMenu
          ? 'Откройте Radio.cmd → 3 и выберите, включить ли автообновление.'
          : 'Откройте Терминал в этой папке и выполните команду:')),
        !useMenu && copyCode('Копировать команду', cmd),
        text('2. Вставьте токен по запросу и нажмите Enter. Ввод скрыт.'),
        copyCode('Копировать личный токен', token),
        small('Токен виден только сейчас. Не отправляйте его друзьям. Если адрес временного туннеля изменится, настройте рацию заново.')
      );
    } catch (err) { fail(err); }
  };
  show('РАЦИЯ НА ИГРОВОМ ПК',
    row(badge(me.radioOnline ? 'На связи' : 'Не в сети', me.radioOnline ? 'good' : ''),
      me.radioVersion && badge(me.radioVersion), me.radioVersion && badge(me.radioAuto ? 'Автообновление' : 'Вручную')),
    me.radioAuto
      ? text('Рация проверяет подписанные релизы раз в 6 часов вне игры. Отключить: Radio.cmd → 2.')
      : text('Уже подключали ПК? Закройте EFT, распакуйте архив и выберите Radio.cmd → 1. Дальше рация обновится сама вне игры. Токен сохранится.'),
    download(),
    el('details', 'entry', el('summary', '', 'Разговор с ИИ · Ctrl+Alt+7'),
      text('Рация 2.8+. При первом нажатии разрешите передачу текста ИИ. Нажмите снова, держите 7, пока говорите, и отпустите для ответа. До 18 секунд.'),
      text('«Как найти воду на Таможне?» → «А если ключа нет?» Скажите «Повтори» или «Новый разговор».'),
      small('История личная: 4 ответа, до 10 минут или смены карты либо рейда. Звук не сохраняется. ИИ через OMP получает текст и данные рейда. Резерв Gemini — вопрос, свои прошлые реплики и публичные справки. Не диктуйте секреты. Выключить: Radio.cmd → 5.')),
    el('details', 'entry', el('summary', '', 'Быстрая справка без ИИ · Ctrl+Alt+6'),
      text('Первое нажатие запрашивает разрешение Windows-рации. Затем удерживайте 6, пока говорите, и отпустите для ответа.'),
      text('«Куда идти дальше?», «Какой выход?», «Что собрать?», «Ключи», «Кто жив?», «Итоги рейда».'),
      small('До 6 секунд звука в Штаб, без сохранения. Нужна рация 2.7 или новее. Отключить: Radio.cmd → 4.')),
    small('PrtScn — поделиться позицией по имени снимка. Ctrl+Alt+1 — машина уехала · 2 — ООН враждебна · 3 — погиб · 4 — сбор · 5 — план Б.'),
    small('Рация читает логи EFT без доступа к памяти и оверлеев. Нет гарантии одобрения BattlEye.'),
    button('Подключить ПК', 'radio', () => confirmAction('Выпустить новый токен?',
      'Это отключит прежний ПК. Для обновления рации новый токен не нужен.', pair, 'Получить токен'), 'primary'),
    button('Отозвать мой токен', 'cross', async () => {
      try {
        await api('radio/token', undefined, undefined, 'DELETE');
        modal.close();
        notify('Токен рации отозван');
      } catch (err) { fail(err); }
    }, 'danger')
  );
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
      const update = async (kind, fields) => {
        if (await act(kind, {target: p.id, ...fields}, {keepModal: true})) openAdminPanel();
      };
      controls.append(button(p.joined ? 'Убрать с рейда' : 'Добавить в рейд', null, () => update('join', {on: !p.joined})));
      if (raid.active && p.joined) controls.append(
        button('Погиб', 'skull', () => update('status', {value: 'dead'}), 'danger'),
        button('Вышел', 'check', () => update('status', {value: 'out'}), 'checked')
      );
      controls.append(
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
      button('Создать общую ссылку', 'team', () => openAccessModal('invite', true)),
      revokeInvitesButton(),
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
    button('EFT-Radio · GPS, голос и хоткеи', 'radio', openRadioPairing, 'untar-btn'),
    external(botLink('brief'), 'Сводка и автоитоги в Telegram'),
    button('Модификаторы UNTAR', 'sliders', openModifiersBuilder),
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
  fail(new Error('Не удалось получить модификаторы. Проверьте связь со штабом.'));
  return null;
}

async function openModifiersBuilder() {
  const list = await loadModifiersCatalog();
  if (!list) return;
  const selected = new Set(me.modifiers || []);
  let filterText = '';
  let filterCat = 'all';

  const gaugePoints = el('span', 'mod-points');
  const gaugeHint = small('');
  const grid = el('div', 'mod-grid');
  const save = button('Сохранить в профиль', 'check', () => act('set_modifiers', {items: [...selected]}, {toast: 'Модификаторы сохранены'}), 'primary');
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
    const invalid = list.filter(m => selected.has(m.id) && hasConflict(m));
    save.disabled = invalid.length > 0;
    gaugePoints.classList.toggle('negative', pts < 0 || save.disabled);
    gaugeHint.textContent = save.disabled
      ? `Конфликт: ${invalid.map(m => m.name).join(', ')}. Уберите несовместимые перки.`
      : pts < 0
      ? 'Отрицательный баланс — добавьте негативные модификаторы до ≥ 0.'
      : `Выбрано: ${selected.size}. Сверьте очки и условия в клиенте.`;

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
      const conflicted = hasConflict(m);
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
      save,
      button('Сбросить всё', 'cross', () => { selected.clear(); paint(); })
    ),
    {__modalOpts: {wide: true}}
  );
}

function renderModifierTags(p) {
  const f = p.modifierFlags || {};
  const tags = [];
  if (f.firPouch) tags.push(['ЭПСИЛОН X · FIR', 'good']);
  if (f.brokenPouch) tags.push(['ПОДСУМОК ОГРАНИЧЕН', 'bad']);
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
    const name = map.image ? map.name : `${map.name} · без схемы`;
    const b = button(rec ? `${name} · по задачам` : name, selected ? 'check' : 'map', () => act('map', {value: map.id}), rec ? 'checked' : '');
    b.disabled = selected;
    return b;
  });
  show('ЛОКАЦИЯ РЕЙДА',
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

function scanStash() {
  openStash({show, el, row, stack, badge, button, text, small, fail, modal});
}

function showDebrief() {
  const [title, ...lines] = state.after;
  show(title, ...lines.map(line => text(line, 'step')),
    row(button('Сверить схрон', 'loot', scanStash, 'ochre-btn'),
      button('Мои задачи', 'quest', () => { modal.close(); navigate('personal'); })),
    external(botLink('brief'), 'Получать итоги в Telegram'));
}

function showRoute() {
  const list = stack();
  for (const [i, stop] of (state.route || []).entries()) {
    const title = `${i + 1}. ${stop.title}`;
    const label = stop.kind === 'backup' ? 'План Б' : stop.kind === 'exit' ? 'Выход' : '';
    const action = stop.hasPos ? button(title, 'target', () => {
      if (draft.raid !== raid.number || draft.map !== raid.map || state.route?.[i] !== stop &&
          JSON.stringify(state.route?.[i]) !== JSON.stringify(stop)) {
        if (state.route?.length) showRoute(); else modal.close();
        notify('Маршрут изменился. Выберите точку заново.');
        return;
      }
      modal.close();
      atlas.showRoute(true);
      atlas.focus(stop);
      $('atlas').scrollIntoView({block: 'nearest'});
    }, 'link') : el('strong', '', title);
    const visit = stop.id && raid.active && me.joined && me.status === 'alive'
      ? button(stop.visited ? 'Вернуть' : 'Прошли', stop.visited ? 'back' : 'check',
        () => act('visit', {value: stop.id, on: !stop.visited}), stop.visited ? 'link' : 'checked')
      : null;
    list.append(el('article', 'entry', row(action, label && badge(label, 'brass'),
      stop.visited && badge('Пройдено', 'good'), visit),
      stop.detail && text(stop.detail), !stop.hasPos && small('Без точной привязки')));
  }
  show('МАРШРУТ ОТРЯДА', small('Нажмите цель, чтобы приблизить. «Прошли» сдвигает маршрут для всех, но не закрывает квест. Линии показывают порядок, а не безопасный путь.'), list);
  draft.refresh = () => {
    if (!state.route?.length) return modal.close();
    const scroll = modal.scrollTop;
    showRoute();
    modal.scrollTop = scroll;
  };
}

function renderRaid() {
  const map = maps.get(raid.map) || catalog.maps[0];
  const members = state.players.filter(p => p.joined);
  const phase = raid.active ? (raid.group ? 'В РЕЙДЕ · ГРУППА' : 'В РЕЙДЕ · СОЛО') : 'СБОР';
  const ended = raid.active && members.length && members.every(p => p.status !== 'alive');
  $('phase').textContent = `РЕЙД ${String(raid.number).padStart(2, '0')} · ${ended ? 'ЗАВЕРШЁН' : phase}`;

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
    heading('ОТРЯД', 'team', row(badge(`${members.length}/${state.players.length}`, 'brass'),
      state.admin && tool('Пригласить в отряд', 'plus', () => openAccessModal('invite')))),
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
    heading('КОМУ ЧТО НУЖНО', null,
      row(
        button('Схрон', 'loot', scanStash),
        tool('Добавить предмет', 'plus', () => needForm())
      )
    )
  );

  const myFoundCount = (me.needs || []).reduce((acc, n) => acc + (n.found || 0), 0);
  if (myFoundCount > 0) {
    const hasFirPouch = !!me.modifierFlags?.firPouch;
    supply.append(el('div', 'batch-bar',
      button(`Вышел: зачесть (${myFoundCount})`, 'check', () => act('settle_all', {value: 'survived'}, {toast: 'Все находки зачтены'}), 'checked'),
      deathButton(hasFirPouch)
    ));
  }

  let hasNeeds = false;
  for (const p of state.players) {
    for (const n of p.needs || []) {
      hasNeeds = true;
      supply.append(needRow(n, p));
    }
  }
  if (!hasNeeds) supply.append(small('Запишите, что ищете. Поиск «Брать?» покажет друзьям ваши предметы.'), button('Добавить предмет', 'plus', () => needForm(), 'link'));

  // ---- RIGHT TOP: PLAN B ----
  const plan = $('plan');
  plan.replaceChildren(heading('ПЛАН Б', 'routes', badge(raid.active ? 'По отметкам' : 'Подготовка', 'brass')));
  if (state.after?.length && (ended || me.status !== 'alive' || !raid.active)) {
    plan.append(button('Разбор рейда', 'list', showDebrief, 'ochre-btn'));
    if (ended || me.status !== 'alive') plan.append(text(state.after[0], 'step-primary'));
  }
  if (state.route?.length) {
    const next = state.route.findIndex(stop => stop.id && !stop.visited);
    plan.append(button(`Маршрут отряда · ${state.route.length}`, 'routes', showRoute, 'ochre-btn'));
    if (next >= 0 && raid.active && me.joined && me.status === 'alive') {
      const stop = state.route[next];
      plan.append(row(text(`${next + 1}. ${stop.title}`, 'step'),
        button('Прошли', 'check', () => act('visit', {value: stop.id, on: true}), 'link')));
    }
  }
  for (const line of state.plan || []) {
    const cls = line.startsWith('По отметкам всех:') ? 'step step-primary' : line.startsWith('План Б:') ? 'step step-backup' : 'step';
    plan.append(text(line, cls));
  }
  if (!raid.active && members.length) {
    const ready = members.filter(p => p.ready).length;
    plan.append(el('div', 'preflight',
      el('strong', '', `ГОТОВЫ ${ready} / ${members.length}`),
      text('Сверьте квесты, ключи, евро/рубли на автовыход и личные модификаторы.')
    ));
    plan.append(button('Выбрать задания', 'quest', openQuests, 'link'));
  } else if (raid.active && me.joined && me.status === 'alive') {
    plan.append(button(
      me.hostile ? 'ООН враждебна мне · снять' : 'ООН враждебна мне',
      'warn',
      () => act('hostile', {on: !me.hostile}),
      me.hostile ? 'danger' : 'untar-btn'
    ));
  }
  if (state.season) {
    const details = el('details', 'season', el('summary', '', 'Сводка сезона'),
      button('Рация и правила ООН', 'radio', () => guidePopup(guides.get('untar-radio')), 'link'), text(state.season));
    details.open = seasonOpen;
    details.ontoggle = () => { seasonOpen = details.open; };
    plan.append(details);
  }

  const exitsPanel = $('exits');
  exitsPanel.replaceChildren(heading('ВЫХОДЫ', 'exit', canManage() && tool('Добавить выход', 'plus', () => addExit())));
  if (raid.exits?.length) {
    exitsPanel.append(row(button('Сверить по O · O', 'list', openBatchExitsModal, 'ochre-btn')));
    const live = members.filter(p => p.status === 'alive');
    raid.exits.forEach((exit, i) => exitsPanel.append(exitRow(exit, live, i)));
  } else exitsPanel.append(small('Пока нет выходов из игры.'));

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
    route: state.route || [],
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
    const kindTag = ex.requiresUN ? ' [АВТО · ООН]' : ex.kind === 'un' ? ' [ООН]' : ex.kind === 'car' ? ' [АВТО]' : ex.kind === 'solo' ? ' [СОЛО]' : '';
    list.append(el('label', 'checkbox', cb, `${ex.name}${kindTag}`));
  }
  const f = form('Сохранить мои отметки', () => {
    const batch = [];
    for (const [name, {cb, initialOn}] of checks.entries()) {
      if (cb.checked !== initialOn) batch.push({kind: 'confirm', value: name, on: cb.checked});
    }
    if (!batch.length) { modal.close(); return; }
    actBatch(batch, {toast: `Обновлено выходов: ${batch.length}`});
  }, small('Дважды нажмите O в игре. Отметьте только доступные вам выходы, условия которых выполнены.'), list);
  show('БЫСТРАЯ СВЕРКА ВЫХОДОВ', f);
}

function memberCard(p) {
  const status = raid.active ? statuses[p.status] : p.ready ? 'Готов' : 'Сбор';
  const color = raid.active ? ({dead: 'bad', run: 'caution', alive: 'good', out: 'good'})[p.status] : p.ready ? 'good' : '';
  const head = el('div', 'player',
    el('span', 'avatar', initial(p)),
    el('strong', '', p.name, me.id === p.id && small(' · я')),
    p.radioOnline && badge('Рация', 'good'),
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

function addExit(exit) {
  const name = input(exit?.name || '', 56, 'Как в списке по O · O');
  name.readOnly = !!exit;
  const kind = options(exitKinds, 'Тип выхода', exit?.kind || 'normal');
  show(exit ? 'ИЗМЕНИТЬ УСЛОВИЕ' : 'ДОБАВИТЬ ВЫХОД',
    form('Сохранить для отряда', () => act('addExit', {value: name.value, extra: kind.value}),
      label('Название в игре', name), label('Тип выхода', kind),
      small('Сохранится до сброса сезона. Изменение условия сбросит отметки этого выхода.')
    )
  );
}

function toggleExit(ex) {
  const on = !me.exits?.includes(ex.name);
  return act('confirm', {value: ex.name, on}, {toast: on ? `Отмечен: ${ex.name}` : `Отметка снята: ${ex.name}`});
}

function exitInfo(ex) {
  const value = ex.name;
  const mine = me.exits?.includes(value);
  const confirmed = state.players.filter(p => p.joined && p.status === 'alive' && p.exits?.includes(value));
  const controls = row();
  if (!ex.closed) controls.append(button(mine ? 'Снять мою отметку' : 'Есть у меня по O · O', 'check', () => toggleExit(ex), 'primary'));
  if (ex.hasPos) controls.append(button('На карте', 'target', () => { modal.close(); atlas.focusExit(ex); }));
  const manage = row();
  if (canManage()) {
    manage.append(button('Изменить тип', 'edit', () => addExit(ex)),
      button(ex.closed ? 'Открыть для всех' : 'Закрыть для всех', null, () => act('closeExit', {value, on: !ex.closed}), ex.closed ? '' : 'danger'));
    if (state.exitOverrides?.[raid.map]?.some(e => e.name === value)) {
      manage.append(button('Отменить правку', 'back', () => act('remove_exit_override', {value})));
    }
  }
  show(value, text(`${exitKinds[ex.kind]} · ${ex.reason}`),
    ex.requiresUN && text('Всем выжившим нужен нейтралитет ООН. Повторно проверьте условие перед эвакуацией.', 'callout ochre'),
    confirmed.length && small('Сверили: ' + confirmed.map(p => p.name).join(', ')),
    ex.note && small(ex.note), !ex.hasPos && small('Точка на карте не подтверждена.'),
    controls, manage);
}

function exitRow(ex, live, i) {
  const value = ex.name;
  const mine = me.exits?.includes(value);
  const confirmed = live.filter(p => p.exits?.includes(value)).length;
  const mark = button('', null, () => ex.closed ? exitInfo(ex) : toggleExit(ex), 'confirm-exit');
  mark.setAttribute('aria-pressed', String(!!mine && !ex.closed));
  mark.title = ex.reason;
  mark.append(el('span', 'exit-id', String(i + 1)), value);
  if (ex.closed) mark.append(small('Закрыт', 'bad'));
  else if (ex.verdict === 'no') mark.append(small('Нет', 'bad'));
  else if (live.length) mark.append(small(`${confirmed}/${live.length}`, ex.verdict === 'yes' ? 'good' : ''));
  const node = el('article', `exit-entry ${ex.verdict}`, mark, tool(`Условия: ${value}`, 'down', () => exitInfo(ex)));
  node.classList.toggle('highlighted', highlightedExit === value);
  node.dataset.exitRow = value;
  node.onmouseenter = () => atlas.highlightExit(value);
  node.onmouseleave = () => atlas.highlightExit('');
  return node;
}

function fieldReport() {
  const exits = raid.exits || [];
  const count = exits.filter(e => e.verdict === 'yes').length;
  return el('div', 'field-report stack',
    el('div', 'kicker', 'КОНЕЦ ПУТИ · 4–8 ИГРОКОВ · 40 МИН'),
    el('h2', '', count ? `Общих выходов: ${count}` : 'Сверьте выходы в игре'),
    text('Проверенной схемы и привязки GPS пока нет. Дважды нажмите O. Запишите выходы один раз на отряд, потом каждый отметит свои.'),
    row(canManage() && button('Записать выходы', 'plus', recordExits, 'primary'),
      exits.length > 0 && button('Отметить мои', 'list', openBatchExitsModal)),
    button('На поводу · как начать цепочку', 'quest', openGuidingHand, 'link')
  );
}

function recordExits() {
  const field = Object.assign(el('textarea'), {rows: 5, required: true, maxLength: 1800});
  show('ВЫХОДЫ ИЗ ИГРЫ', form('Добавить и отметить у меня', () => {
    const key = s => s.toLowerCase().replace(/ё/g, 'е').replace(/[- ._/]/g, '');
    const present = new Set((raid.exits || []).map(e => key(e.name)));
    const names = new Map(field.value.split(/[\n;,]+/).map(s => s.trim()).filter(Boolean).map(s => [key(s), s]));
    if (!names.size) return fail(new Error('Введите название выхода.'));
    const actions = [];
    for (const [id, value] of names) if (!present.has(id)) actions.push({kind: 'addExit', value, extra: 'normal'});
    actions.push({kind: 'confirm_preset', items: [...names.values()], on: true});
    actBatch(actions, {toast: 'Список передан отряду'});
  }, label('По одному на строку или через запятую', field),
    small('Указывайте только проверенные выходы. Особые условия можно выставить в списке выходов.')));
}

function locate(items, mapId) {
  const search = input('', 64, 'Название, метка или позывной');
  const results = el('div', 'stack map-results');
  function filter() {
    const norm = s => s.toLowerCase().replace(/ё/g, 'е').replace(/[ .-]/g, '');
    const q = norm(search.value);
    const entries = items.filter(p => norm(p.name).includes(q));
    results.replaceChildren(...entries.map(p => {
      const b = button(p.name, null, () => {
        if (raid.map !== mapId) return fail(new Error('Локация сменилась. Откройте поиск заново.'));
        modal.close();
        p.go();
      });
      b.append(small(p.section));
      return b;
    }));
    if (!entries.length) results.append(small('Совпадений нет. Попробуйте часть названия.'));
  }
  search.oninput = filter;
  search.onkeydown = e => { if (e.key === 'Enter') results.querySelector('button')?.click(); };
  filter();
  show('НАЙТИ НА КАРТЕ', search, results);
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
  external, notify, locate, fieldReport,
  select: pinInfo,
  place: (x, y, floor) => {
    if (!canManage()) return notify('Ставить метки могут участники рейда.');
    const details = {x, y, items: floor ? [floor] : []};
    const choices = Object.entries(pinKinds).map(([extra, value]) => button(value, 'pin',
      () => act('pin', {...details, extra, value}), extra === 'rally' ? 'primary' : ''));
    show('МЕТКА ОТРЯДА', el('div', 'choices', ...choices),
      button('Подписать вручную', 'edit', () => edit('pin', 'Подпись метки для отряда', '', 64, details)));
  },
  list: () => show('МЕТКИ ОТРЯДА', ...(raid.pins || []).map((p, i) => button(`${i + 1} · ${p.label}`, 'pin', () => pinInfo(p)))),
  selectExit: exitInfo,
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
    small([p.name, !p.joined && 'вне рейда', guides.get(n.source)?.title].filter(Boolean).join(' · '))
  );

  if (p.id === me.id) {
    const step = el('div', 'qty-step');
    if (raid.active) {
      const dec = button('−1', null, () => act('found', {value: n.item, count: n.found - 1}));
      dec.disabled = n.found <= 0;
      const inc = button('+1', null, () => act('found', {value: n.item, count: n.found + 1}), 'checked');
      inc.disabled = n.found >= n.count;
      step.append(dec, inc);
    }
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

function deathButton(hasFirPouch) {
  return button(hasFirPouch ? 'Погиб: сверить FIR' : 'Погиб: сбросить', 'skull',
    () => act('settle_all', {value: 'dead', on: hasFirPouch}, {
      toast: hasFirPouch ? 'Зачтите только FIR-предметы, которые остались в подсумке' : 'Находки сброшены',
    }), 'danger');
}

function guideMapNames(g) {
  return g.maps?.map(id => maps.get(id)?.name).filter(Boolean).join(', ') || maps.get(g.map)?.name;
}

function guideOnMap(g, id) {
  return g.map === id || g.maps?.includes(id);
}

function openGuidingHand() {
  const steps = catalog.guides.filter(g => g.id.startsWith('eotl-'));
  const quests = steps.filter(g => g.kind === 'quest');
  const done = g => me.done?.includes(g.id);
  const taken = g => me.tasks?.includes(g.id);
  const first = quests.find(taken) || (quests.some(done) && quests.find(g => !done(g))) || steps[0];
  const heading = el('div', 'kicker');
  const list = el('div', 'stack route-steps');
  const pick = options({}, 'Этап цепочки');
  const card = el('article', 'stack');
  let current = first;
  function paint() {
    heading.textContent = `НА ПОВОДУ · СДАНО ${quests.filter(done).length} / ${quests.length}`;
    list.replaceChildren();
    pick.replaceChildren();
    for (const [i, g] of steps.entries()) {
      const title = i ? `${i}. ${g.title.split(' · ')[0]}` : 'Как начать';
      const status = done(g) ? 'Сдано' : taken(g) ? 'В работе' : '';
      const b = button(title, done(g) ? 'check' : null, () => { current = g; paint(); });
      if (taken(g)) b.append(badge(status, 'brass'));
      b.setAttribute('aria-current', g === current ? 'step' : 'false');
      list.append(b);
      pick.add(new Option(status ? `${title} · ${status}` : title, g.id, false, g === current));
    }
    const names = guideMapNames(current);
    card.replaceChildren(el('h2', '', current === steps[0] ? 'Допуск к цепочке' : current.title));
    if (current.kind === 'quest' && names) card.append(small(names));
    card.append(text(current.text, 'prose'));
    if (current.needs?.length) {
      card.append(text(current.needs.map(n => `${n.count} × ${n.item}`).join('\n'), 'callout ochre prose'));
    }
    card.append(current.kind === 'quest' ? guideActions(current) : external(current.url, 'Где домофон'));
  }
  pick.onchange = () => { current = guides.get(pick.value); paint(); };
  paint();
  show('КОНЕЦ ПУТИ', heading, el('div', 'route-guide', list, pick, card), {__modalOpts: {wide: true}});
  draft.refresh = paint;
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
    modTags || small(me.modifiers?.length ? `Модификаторов: ${me.modifiers.length}` : 'Модификаторы UNTAR не настроены'),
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
    row(button('Выбрать задания', 'plus', openQuests, 'link'),
      button('Конец пути', 'routes', openGuidingHand, 'ochre-btn'),
      button('Рация UNTAR', 'radio', () => guidePopup(guides.get('untar-radio')), 'untar-btn'))
  );
  for (const id of active) if (guides.has(id)) quests.append(personalQuestRow(guides.get(id), false));

  const finished = el('section', 'panel', heading('ВЫПОЛНЕНО', 'check', badge(done.length, 'good')));
  for (const id of done) if (guides.has(id)) finished.append(personalQuestRow(guides.get(id), true));

  const loot = el('section', 'panel',
    heading('МОЙ ЛУТ', 'loot', tool('Добавить предмет', 'plus', () => needForm())),
    row(button('Разобрать схрон', 'loot', scanStash, 'ochre-btn'),
      state.after?.length ? button('Разбор рейда', 'list', showDebrief) : null),
    small('В рейде «+1» отмечает предмет в рюкзаке. После выхода зачтите то, что донесли до схрона.')
  );
  const myFoundCount = (me.needs || []).reduce((acc, n) => acc + (n.found || 0), 0);
  if (myFoundCount > 0) {
    const hasFirPouch = !!me.modifierFlags?.firPouch;
    loot.append(el('div', 'batch-bar',
      button(`Вышел: зачесть всё (${myFoundCount})`, 'check', () => act('settle_all', {value: 'survived'}, {toast: 'Все находки зачтены'}), 'checked'),
      deathButton(hasFirPouch)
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
  const mapName = guideMapNames(g);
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
  if (g.id === 'eotl-route') actions.append(button('Все задания «На поводу»', 'routes', openGuidingHand, 'ochre-btn'));
  if (g.kind === 'build') actions.append(button('Сборки в Арсенале', 'weapon', () => {
    modal.close();
    navigate('arsenal', '#arsenal?view=guns');
  }));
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
  const meta = [guideKinds[g.kind], g.trader, guideMapNames(g), g.minLevel ? `ур. ${g.minLevel}` : ''].filter(Boolean).join(' · ');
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
    if (whereFilter.value && !guideOnMap(g, whereFilter.value)) continue;
    if (traderFilter.value && g.trader !== traderFilter.value) continue;
    rows.push(g);
  }
  const container = $('guides');
  container.replaceChildren(heading('ГАЙДЫ И ЗАДАНИЯ', 'book', badge(rows.length, 'brass')));
  if (kindFilter.value === 'build') {
    container.append(button('Арсенал · Сборки по уровню торговцев и ценам', 'weapon',
      () => navigate('arsenal', '#arsenal?view=guns'), 'primary'));
  }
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
  whereFilter.value = catalog.guides.some(g => g.kind === 'quest' && guideOnMap(g, raid.map)) ? raid.map : '';
  traderFilter.value = '';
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
  $('answer').textContent = 'Проверяем справочник…';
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
