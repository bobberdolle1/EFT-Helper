import {createAtlas} from './map.js';

const $ = id => document.getElementById(id);
const modal = $('modal');
const statuses = {alive:'Жив', dead:'Погиб', out:'Вышел', run:'Пробежка'};
const exitKinds = {normal:'Обычный', car:'Машина', un:'ООН', solo:'Соло'};
const guideKinds = {quest:'Задания', build:'Сборки', ammo:'Патроны', tip:'Советы', hideout:'Убежище', map:'Карты'};
const pages = ['raid', 'personal', 'reference', 'assistant'];
let state, me, raid, catalog, guides, maps, pendingSync, pollTimer, toastTimer;
let page = 'raid', panel = 'plan', changing = false, modalRevision;

// Pass untrusted values only as text nodes or input values.
function el(tag, cls, ...children) {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  for (const child of children) if (child != null && child !== false) node.append(child);
  return node;
}
const text = (value, cls) => el('p', cls, value);
const small = value => el('small', '', value);
const row = (...nodes) => el('div', 'row', ...nodes);
const stack = (...nodes) => el('div', 'stack', ...nodes);
const badge = (value, cls = '') => el('span', `badge ${cls}`, value);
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
function tool(title, glyph, click) {
  const b = button('', glyph, click, 'tool');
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
function input(value = '', maxLength = 160) {
  return Object.assign(el('input'), {value, maxLength, required:true});
}
function countInput(value, min, max) {
  return Object.assign(el('input'), {value, min, max, type:'number', inputMode:'numeric', required:true});
}
function options(entries, label, value = '') {
  const select = el('select');
  select.setAttribute('aria-label', label);
  for (const [id, name] of Object.entries(entries)) select.add(new Option(name, id));
  select.value = value;
  return select;
}
const label = (title, control) => el('label', '', title, control);
function form(save, submit, ...nodes) {
  const f = el('form', 'stack', ...nodes, el('button', 'primary', save));
  f.onsubmit = e => { e.preventDefault(); submit(); };
  return f;
}
function show(title, ...nodes) {
  modalRevision = state.revision;
  $('modal-title').textContent = title;
  $('contents').replaceChildren(...nodes);
  $('modal-error').hidden = true;
  if (!modal.open) modal.showModal();
  modal.scrollTop = 0;
  $('contents').querySelector('input:not([readonly])')?.focus();
}
$('close').onclick = () => modal.close();
modal.addEventListener('close', () => {
  if (!modal.open) $('contents').replaceChildren();
});
function notify(message) {
  $('notice').textContent = message;
  $('notice').hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { $('notice').hidden = true; }, 4200);
}
function fail(err) {
  if (modal.open) {
    $('modal-error').hidden = false;
    $('modal-error').textContent = err.message;
    $('modal-error').scrollIntoView({block:'nearest'});
  } else notify(err.message);
}
function confirmAction(title, description, submit, save) {
  show(title, text(description), button(save, null, submit, 'primary'));
}

async function api(path, body, signal) {
  let response;
  try {
    response = await fetch(`/api/${path}`, body === undefined ? {cache:'no-store', signal} : {
      method:'POST', headers:{'Content-Type':'application/json'}, body:JSON.stringify(body)
    });
  } catch {
    throw new Error('Нет связи со штабом. Проверьте подключение.');
  }
  if (response.status === 401 && path !== 'login') {
    if (state) location.reload();
    return null;
  }
  const data = await response.json();
  if (!response.ok) {
    const err = new Error(data.error || 'Штаб не принял запрос.');
    err.status = response.status;
    throw err;
  }
  return data;
}

async function act(kind, details = {}) {
  if (changing) return fail(new Error('Дождитесь сохранения предыдущего действия.'));
  // A dialog may outlive changes from another device, including a loot settlement.
  const revision = modal.open ? modalRevision : state.revision;
  if (revision !== state.revision) {
    modal.close();
    notify('Данные изменились. Сверьте их и откройте форму заново.');
    return;
  }
  changing = true;
  try {
    const result = await api('action', {kind, raid:raid.number, revision, ...details});
    modal.close();
    if (result) apply(result);
  } catch (err) {
    if (err.status === 409) {
      // The response can arrive ahead of the event stream.
      const current = await api('state').catch(() => null);
      if (current) apply(current);
      if (revision !== state.revision) modal.close();
    }
    if (page === 'raid') renderRaid();
    fail(err);
  } finally { changing = false; }
}

function apply(next) {
  if (state && next.me !== state.me) { location.reload(); return; }
  if (state && next.revision < state.revision) return;
  if (state && next.revision === state.revision && next.ai === state.ai && next.season === state.season) return;
  if (modal.open && (next.raid.number !== raid.number || next.raid.map !== raid.map)) {
    modal.close();
    if (!changing) notify('Отряд сменил рейд или карту. Сверьте данные.');
  }
  const refresh = state && state.season !== next.season;
  state = next;
  if (refresh) api('catalog').then(updated => {
    if (!updated || next.season !== state.season) return;
    catalog = updated;
    guides = new Map(updated.guides.map(g => [g.id, g]));
    clearSearch();
    render();
  }).catch(fail);
  raid = state.raid;
  me = state.players.find(p => p.id === state.me);
  $('nickname').textContent = me.name;
  $('avatar').textContent = initial(me);
  render();
}

function syncStatus(online) {
  $('sync').textContent = online ? 'На связи' : 'Не синхронизировано';
  $('sync').classList.toggle('offline', !online);
  $('sync').title = online ? 'Обновить состояние' : 'Данные могли устареть. Нажмите для подключения.';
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
    } finally { clearTimeout(timeout); }
  }
}
$('sync').onclick = connect;
window.addEventListener('pageshow', e => { if (e.persisted && state) connect(); });
window.addEventListener('online', () => { if (state) connect(); });
window.addEventListener('offline', () => { if (state) syncStatus(false); });
async function start(next) {
  $('boot').hidden = $('login').hidden = true;
  if (!next) {
    $('login').hidden = false;
    return;
  }
  catalog = await api('catalog');
  if (!catalog) return start(null);
  maps = new Map(catalog.maps.map(map => [map.id, map]));
  guides = new Map((catalog.guides || []).map(g => [g.id, g]));
  initFilters();
  $('app').hidden = false;
  apply(next);
  connect();
}
function bootError(err) {
  $('boot').hidden = false;
  $('boot').replaceChildren(err.message, button('Повторить', 'back', () => location.reload()));
}
$('auth').onsubmit = async e => {
  e.preventDefault();
  const f = e.target, submit = f.querySelector('button');
  $('login-error').hidden = true;
  submit.disabled = true;
  try {
    const result = await api('login', {name:f.elements.name.value.trim(), code:f.elements.code.value.trim()});
    f.reset();
    await start(result).catch(bootError);
  } catch (err) {
    $('login-error').textContent = err.message;
    $('login-error').hidden = false;
  } finally { submit.disabled = false; }
};

function navigate(next) {
  page = next;
  render();
  window.scrollTo(0, 0);
}
function render() {
  for (const name of pages) $(name).hidden = page !== name;
  document.querySelectorAll('[data-page]').forEach(b => b.setAttribute('aria-current', b.dataset.page === page ? 'page' : 'false'));
  if (page === 'raid') renderRaid();
  if (page === 'personal') renderPersonal();
  if (page === 'reference') renderGuides();
  if (page === 'assistant') {
    $('ask').hidden = !state.ai;
    $('ai-status').textContent = state.ai ? 'Не отправляйте коды или личные данные. Ответ ИИ может быть неточным — условия сверяйте в игре.' : 'ИИ сейчас не подключён. Поиск по предметам и гайдам доступен в справочнике.';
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

function edit(kind, title, initial = '', limit = 160, details = {}) {
  const field = input(initial, limit);
  const optional = kind === 'goal' || kind === 'keys';
  field.required = !optional;
  const f = form('Сохранить', () => act(kind, {...details, value:field.value.trim()}), label(title, field));
  if (optional && initial) f.append(button('Очистить', 'cross', () => act(kind, {value:''})));
  show(kind === 'pin' ? 'Новая метка' : 'Мои данные', f);
}
function copyCode(label, value) {
  const field = input(value);
  field.readOnly = true;
  field.onclick = () => field.select();
  const copy = button(label, 'copy', async () => {
    try {
      await navigator.clipboard.writeText(value);
      copy.replaceChildren(icon('check'), 'Скопировано');
    } catch {
      field.focus(); field.select();
      copy.textContent = 'Скопируйте выделенный текст';
    }
  });
  return stack(field, copy);
}
async function access(kind, b) {
  const personal = kind === 'pair';
  b.disabled = true;
  try {
    const {code} = await api(kind, {});
    if (!b.isConnected) return;
    show(personal ? 'Личный код' : 'Приглашение',
      text(personal ? 'Этот код открывает ваш профиль. Никому его не передавайте.' : 'Передайте одному другу. Лучше сначала войти через Telegram, а затем получить /web для браузера.'),
      text('Действует 10 минут. Используйте один раз: на сайте ИЛИ в Telegram.', 'caution'),
      copyCode('Копировать код для сайта', code),
      small(personal ? 'Если Telegram ещё не привязан, отправьте эту команду в личку @efthelper_bot:' : 'Для входа в Telegram отправить в личку @efthelper_bot:'),
      copyCode('Копировать команду', `/start ${code}`));
  } catch (err) { fail(err); } finally { b.disabled = false; }
}
function profile() {
  const actions = stack(button('Сменить позывной', 'edit', () => edit('name', 'Позывной', me.name, 32)),
    button('Личный код входа', 'key', e => access('pair', e.currentTarget)));
  if (state.admin) actions.append(button('Пригласить игрока', 'team', e => access('invite', e.currentTarget)));
  actions.append(button('Выйти из штаба', 'exit', () => confirmAction('Выйти из штаба?', 'Для повторного входа нужен новый код. Если Telegram не привязан, сначала получите личный код и привяжите его через /start.', async () => {
    try { await api('logout', {}); location.reload(); } catch (err) { fail(err); }
  }, 'Выйти')));
  show(me.name, actions, small(state.season), external('https://t.me/efthelper_bot', '@efthelper_bot'));
}
$('profile').onclick = profile;

const initial = player => String.fromCodePoint(player.name.codePointAt(0)).toUpperCase();
const canManage = () => me.joined || state.admin;
const undoButton = () => tool('Отменить моё последнее действие', 'back', () => act('undo'));
const goalButton = () => button('Цель', 'target', () => edit('goal', 'Личная цель', me.goal));
const keysButton = () => button('Ключи', 'key', () => edit('keys', 'Ключи и снаряжение', me.keys));
function selectMap() {
  const choices = catalog.maps.map(map => {
    const selected = map.id === raid.map;
    const b = button(map.name, selected ? 'check' : 'map', () => act('map', {value:map.id}));
    b.disabled = selected;
    return b;
  });
  show('Карта рейда', small('Смена карты сбросит готовность, выходы и метки у всего отряда.'), el('div', 'choices', ...choices));
}
function launch() {
  const members = state.players.filter(p => p.joined);
  const notReady = members.filter(p => !p.ready).map(p => p.name);
  show('Начать рейд?', text(`${maps.get(raid.map).name} · ${members.map(p => p.name).join(', ')}`),
    text(notReady.length ? `Не готовы: ${notReady.join(', ')}` : 'Все готовы', notReady.length ? 'caution' : 'good'),
    small('Карта и состав зафиксируются для всех. После спавна каждый сверяет свои выходы в игре.'),
    button('Начать рейд', 'arrow', () => act('launch'), 'primary'));
}
function nextRaid() {
  const pending = state.players.filter(p => p.needs?.some(n => n.found)).map(p => p.name);
  const warning = pending.length ? `Не разобраны находки: ${pending.join(', ')}. ` : '';
  confirmAction('Следующий рейд?', warning + 'Сбросим находки, метки, выходы и статусы у всех. Состав, задачи и список лута сохранятся.', () => act('next'), 'Вернуться в лобби');
}
function renderRaid() {
  const map = maps.get(raid.map);
  const members = state.players.filter(p => p.joined);
  const phase = raid.active ? `В рейде · ${raid.group ? 'группа' : 'соло'}` : 'Сбор';
  $('phase').textContent = `Рейд ${String(raid.number).padStart(2, '0')} / ${phase}`;
  $('location').replaceChildren(!raid.active && canManage() ? button(map.name, 'down', selectMap) : map.name);
  const controls = $('controls');
  controls.replaceChildren(undoButton());
  if (!raid.active) {
    controls.append(button(me.joined ? 'Пропускаю' : 'Иду', me.joined ? null : 'plus', () => act('join', {on:!me.joined}), me.joined ? '' : 'primary'));
    if (me.joined) controls.append(button(me.ready ? 'Готов' : 'Я готов', 'check', () => act('ready', {on:!me.ready}), me.ready ? 'checked' : ''));
    if (canManage() && members.length) controls.append(button('В рейд', 'arrow', launch, 'primary'));
  } else {
    if (me.joined) {
      const status = options(statuses, 'Мой статус', me.status);
      status.onchange = () => act('status', {value:status.value});
      controls.append(status);
    } else controls.append(badge('Наблюдаю'));
    if (canManage()) controls.append(button('Следующий', 'arrow', nextRaid));
  }
  const roster = $('roster');
  roster.replaceChildren(heading('Отряд', 'team', badge(`${members.length} / ${state.players.length}`)), row(goalButton(), keysButton()));
  for (const p of members) roster.append(member(p));
  const bench = state.players.filter(p => !p.joined);
  if (bench.length) roster.append(small(`Вне рейда: ${bench.map(p => p.name).join(', ')}`));
  if (!me.joined && !raid.active) roster.append(text('Нажмите «Иду», чтобы участвовать в выборе карты и плана.', 'muted'));
  const supply = $('supply');
  supply.replaceChildren(heading('Кому что нужно', 'loot', tool('Добавить предмет', 'plus', () => needForm())));
  let found = false;
  for (const p of state.players) {
    for (const n of p.needs || []) {
      found = true;
      supply.append(needRow(n, p));
    }
  }
  if (!found) supply.append(text('Добавьте нужный лут, чтобы отряд знал, что оставить вам.', 'muted'));
  supply.append(button('Брать? Найти предмет', 'search', () => openSearch(), 'link'));
  const plan = $('plan');
  plan.replaceChildren(heading('План Б', 'routes', badge('UNTAR')));
  for (const line of state.plan || []) plan.append(text(line, 'step'));
  if (!raid.active) {
    const ready = members.filter(p => p.ready).length;
    plan.append(el('div', 'preflight', el('strong', '', `Готовы ${ready} из ${members.length}`),
      text('До очереди: проверьте задания, ключи, оплату выхода и нужное снаряжение.')));
    plan.append(button('Выбрать задания', 'quest', openQuests, 'link'));
  } else if (me.joined) {
    plan.append(button(me.hostile ? 'ООН враждебна · снять' : 'ООН враждебна мне', 'warn', () => act('hostile', {on:!me.hostile}), me.hostile ? 'danger' : ''));
    if (me.needs?.some(n => n.found)) plan.append(button('Разобрать находки', 'loot', () => navigate('personal')));
  }
  if (state.season) {
    const details = el('details', 'season', el('summary', '', 'Сводка сезона'), text(state.season));
    details.open = seasonOpen;
    details.ontoggle = () => { seasonOpen = details.open; };
    plan.append(details);
  }
  const exits = $('exits');
  exits.replaceChildren(heading('Выходы', 'exit', canManage() && tool('Добавить выход', 'plus', addExit)),
    small(raid.active ? 'Подтверждайте только свои выходы после проверки условий в игре.' : 'Предварительный список. Условия проверяем в рейде.'));
  for (const exit of raid.exits || []) exits.append(exitRow(exit, members));
  if (!raid.exits?.length) exits.append(text('Выходы не указаны.', 'muted'));
  switchPanel(panel);
  atlas.update(map, raid.pins || []);
}
let seasonOpen = false;
function member(p) {
  const status = raid.active ? statuses[p.status] : p.ready ? 'Готов' : 'Сбор';
  const color = raid.active ? ({dead:'bad', run:'caution', alive:'good', out:'good'})[p.status] : p.ready ? 'good' : '';
  const node = el('article', 'entry', el('div', 'player', el('span', 'avatar', initial(p)),
    el('strong', '', p.name, me.id === p.id && small(' · я')), badge(status, color)));
  if (p.hostile) node.append(text('ООН враждебна', 'bad'));
  if (p.goal) node.append(text(p.goal));
  for (const id of p.tasks || []) {
    const g = guides.get(id);
    if (g) node.append(button(g.title, 'quest', () => guidePopup(g), 'link'));
  }
  if (p.keys) node.append(el('p', 'muted', icon('key'), ' ', p.keys));
  if (p.id === me.id && !p.goal && !p.tasks?.length) node.append(button('Добавить задание', 'plus', openQuests, 'link'));
  return node;
}
function addExit() {
  const name = input('', 56), kind = options(exitKinds, 'Тип выхода', 'normal');
  show('Добавить выход', form('Сохранить', () => act('addExit', {value:name.value, extra:kind.value}), label('Название в игре', name), label('Тип выхода', kind),
    small('Чтобы поменять тип, укажите существующее название. Подтверждения отряда сбросятся.')));
}
function exitRow(exit, members) {
  const value = exit.name;
  const [verdict, color] = {yes:['Сверен', 'good'], no:['Не подходит', 'bad'], check:['Проверить', 'caution']}[exit.verdict];
  const node = el('article', 'entry', row(el('strong', '', value), badge(verdict, color)), small(`${exitKinds[exit.kind]} · ${exit.reason}`));
  const confirmed = members.filter(p => p.exits?.includes(value));
  if (confirmed.length) node.append(small('Подтвердили: ' + confirmed.map(p => p.name).join(', ')));
  const actions = row();
  if (raid.active && !exit.closed && me.joined) {
    const on = me.exits?.includes(value);
    actions.append(button(on ? 'Снять' : 'Подходит мне', 'check', () => act('confirm', {value, on:!on}), on ? 'checked' : ''));
  }
  if (canManage()) {
    const close = () => act('closeExit', {value, on:!exit.closed});
    const title = exit.closed ? 'Открыть' : exit.kind === 'car' ? 'Уехала' : 'Закрыть';
    actions.append(button(title, null, () => !exit.closed && confirmed.length ? confirmAction('Закрыть выход?', `«${value}» станет недоступен. Все подтверждения будут сняты.`, close, 'Закрыть для всех') : close()));
  }
  if (actions.childElementCount) node.append(actions);
  return node;
}

function pinInfo(pin) {
  const owner = state.players.find(p => p.id === pin.owner);
  const actions = stack(button('Показать на карте', 'target', () => { modal.close(); atlas.focus(pin); }));
  if (canManage() && (state.admin || pin.owner === me.id)) actions.append(button('Снять метку', 'cross', () => act('unpin', {value:pin.id})));
  show(pin.label, small(owner?.name || 'Участник отряда'), actions);
}
const atlas = createAtlas({
  external, select:pinInfo,
  place:(x, y) => canManage() ? edit('pin', 'Подпись для отряда', '', 64, {x,y}) : notify('Ставить метки могут участники рейда.'),
  list:() => show('Метки отряда', ...(raid.pins || []).map((p, i) => button(`${i + 1} · ${p.label}`, 'pin', () => pinInfo(p))))
});

function needForm(n, suggestion = '') {
  const item = input(n?.item ?? suggestion, 64);
  item.readOnly = !!n;
  const count = countInput(n?.count ?? 1, 1, 99);
  const fir = Object.assign(el('input'), {type:'checkbox', checked:!!n?.fir});
  const f = form('Сохранить', () => act('need', {value:item.value, count:count.valueAsNumber, on:fir.checked}),
    label('Предмет', item), label('Сколько ещё нужно', count), el('label', 'checkbox', fir, 'Нужна отметка «Найдено в рейде» (FIR)'));
  if (n) f.append(button('Убрать из списка', 'cross', () => act('need', {value:n.item, count:0})));
  else f.append(small('Если предмет уже есть в списке, новый остаток заменит прежний.'));
  show('Мой лут', f);
}
function changeLoot(n, settle) {
  const count = countInput(settle ? n.found : Math.min(n.count, n.found + 1), 0, n.count);
  const hint = settle ? 'Проверьте в схроне, что засчитала игра, включая FIR. Указанное число вычтем из остатка. Ноль — только сбросить находки.'
    : 'Временная отметка до разбора находок. Если потеряли предмет, уменьшите количество или поставьте ноль.';
  show(n.item, form(settle ? 'Зачесть и сбросить находки' : 'Отметить', () => act(settle ? 'settle' : 'found', {value:n.item, count:count.valueAsNumber}),
    text(`Осталось ${n.count} · поднято ${n.found}${n.fir ? ' · нужен FIR' : ''}`),
    label(settle ? 'Сколько засчитать' : 'Сколько сейчас с собой', count), small(hint)));
}
function needRow(n, p) {
  const node = el('article', 'entry', row(el('strong', '', n.item, ` × ${n.count}`), n.fir && badge('FIR', 'caution')),
    small(`${p.name}${p.joined ? '' : ' · вне рейда'}${n.found ? ` · поднято ${n.found}` : ''}`));
  if (p.id === me.id) {
    const actions = row(tool('Изменить остаток', 'edit', () => needForm(n)));
    if (raid.active && me.joined) actions.append(button(n.found ? 'С собой' : 'Нашёл', null, () => changeLoot(n, false)));
    actions.append(button('Зачесть', null, () => changeLoot(n, true)));
    node.append(actions);
  }
  return node;
}
function renderPersonal() {
  const active = me.tasks || [], done = me.done || [];
  const objectives = el('section', 'panel', heading('Цель и ключи', 'target'), text(me.goal || 'Цель не указана'),
    text(me.keys ? `Ключи: ${me.keys}` : 'Ключи не указаны', 'muted'), row(goalButton(), keysButton()));
  const quests = el('section', 'panel', heading('В работе', 'quest', badge(active.length)), button('Добавить задание', 'plus', openQuests, 'link'));
  const finished = el('section', 'panel', heading('Выполнено', 'check', badge(done.length)));
  for (const id of active) if (guides.has(id)) quests.append(guideRow(guides.get(id)));
  for (const id of done) if (guides.has(id)) finished.append(guideRow(guides.get(id)));
  const loot = el('section', 'panel', heading('Мой лут', 'loot', tool('Добавить предмет', 'plus', () => needForm())),
    small('Находки не уменьшают остаток. После рейда нажмите «Зачесть» и укажите, сколько вынесли.'));
  for (const n of me.needs || []) loot.append(needRow(n, me));
  loot.append(button('Добавить предмет', 'plus', () => needForm(), 'link'));
  $('personal').replaceChildren(el('div', 'kicker', me.name), el('div', 'heading', el('h1', '', 'Мои задачи'), undoButton()),
    el('div', 'columns', stack(objectives, quests, finished), loot));
}
function guideActions(g) {
  const actions = row(external(g.url));
  if (g.kind === 'quest') {
    const value = g.id, active = me.tasks?.includes(value), done = me.done?.includes(value);
    if (!done) actions.append(button(active ? 'Убрать' : 'В работу', active ? 'minus' : 'plus', () => act('task', {value, on:!active})));
    actions.append(button(done ? 'Вернуть в работу' : 'Выполнено', done ? 'back' : 'check', () => act('done', {value, on:!done}), active ? 'checked' : ''));
  }
  return actions;
}
function guidePopup(g) {
  show(g.title, text(g.text, 'prose'), guideActions(g));
}
const opened = new Set();
function guideRow(g) {
  const status = me.tasks?.includes(g.id) ? 'В работе' : me.done?.includes(g.id) ? 'Выполнено' : '';
  const summary = el('summary', '', el('strong', '', g.title), status && badge(status, 'good'),
    small([guideKinds[g.kind], maps.get(g.map)?.name].filter(Boolean).join(' · ')));
  const d = el('details', 'entry', summary);
  function fill() {
    if (d.childElementCount === 1) d.append(text(g.text, 'prose'), guideActions(g));
  }
  if (opened.has(g.id)) { d.open = true; fill(); }
  d.ontoggle = () => {
    if (d.open) { opened.add(g.id); fill(); }
    else opened.delete(g.id);
  };
  return d;
}
const kindFilter = $('kind-filter'), whereFilter = $('where-filter');
function initFilters() {
  kindFilter.add(new Option('Все разделы', ''));
  whereFilter.add(new Option('Все локации', ''));
  for (const [kind, name] of Object.entries(guideKinds)) {
    if (catalog.guides?.some(g => g.kind === kind)) kindFilter.add(new Option(name, kind));
  }
  for (const m of catalog.maps) whereFilter.add(new Option(m.name, m.id));
  kindFilter.onchange = whereFilter.onchange = renderGuides;
}
function renderGuides() {
  $('catalog-season').textContent = state.season;
  for (const result of $('matches').querySelectorAll('[data-guide]')) {
    result.lastElementChild.replaceWith(guideActions(guides.get(result.dataset.guide)));
  }
  const rows = [];
  for (const g of guides.values()) {
    if (kindFilter.value && g.kind !== kindFilter.value) continue;
    if (whereFilter.value && g.map !== whereFilter.value) continue;
    rows.push(g);
  }
  const container = $('guides');
  container.replaceChildren(heading('Гайды', 'book', badge(rows.length)));
  if (!rows.length) container.append(text('Здесь пока нет гайдов. Попробуйте другую локацию или раздел.', 'muted'));
  let offset = 0;
  function more() {
    const group = rows.slice(offset, offset + 40);
    offset += group.length;
    container.append(...group.map(guideRow));
    if (offset < rows.length) {
      const next = button('Ещё задания', 'down', () => { next.remove(); more(); });
      container.append(next);
    }
  }
  more();
}
const query = $('lookup').querySelector('input');
let searchID = 0;
function clearSearch() {
  searchID++;
  query.value = '';
  $('matches').replaceChildren();
}
function openSearch() {
  clearSearch();
  kindFilter.value = whereFilter.value = '';
  navigate('reference');
  query.focus();
}
function openQuests() {
  clearSearch();
  kindFilter.value = 'quest';
  whereFilter.value = '';
  navigate('reference');
}
query.oninput = () => { if (!query.value) clearSearch(); };
$('lookup').onsubmit = async e => {
  e.preventDefault();
  const term = query.value.trim();
  if (!term) return;
  const token = ++searchID, results = $('matches');
  results.replaceChildren(text('Поиск…'));
  try {
    const hits = await api(`search?q=${encodeURIComponent(term)}`);
    if (token !== searchID) return;
    results.replaceChildren(heading(`Поиск: ${term}`, 'search', tool('Очистить поиск', 'cross', clearSearch)));
    if (term.length <= 64) results.append(button('Добавить в мой лут', 'plus', () => needForm(null, term), 'link'));
    if (!hits?.length) results.append(text('Ничего не найдено. Проверьте название.', 'muted'));
    for (const hit of hits || []) {
      const guide = catalog.guides?.find(g => g.title === hit.title && g.url === hit.url);
      const result = el('article', 'panel', el('h3', '', hit.title), text(hit.text, 'prose'), guide ? guideActions(guide) : external(hit.url));
      if (guide) result.dataset.guide = guide.id;
      results.append(result);
    }
  } catch (err) { if (token === searchID) results.replaceChildren(text(err.message, 'error')); }
};
$('local-search').onclick = openSearch;
$('ask').onsubmit = async e => {
  e.preventDefault();
  const submit = e.target.querySelector('button'), question = e.target.querySelector('textarea').value.trim();
  if (!question) return;
  submit.disabled = true;
  $('answer').textContent = 'Ждём ответ…';
  try {
    const {answer} = await api('ask', {query:question});
    $('answer').replaceChildren(el('strong', '', question), text(answer, 'prose'));
  } catch (err) { $('answer').textContent = err.message; } finally { submit.disabled = false; }
};

api('state').then(start).catch(bootError);
