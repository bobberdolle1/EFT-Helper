const tasks = {quest: 'Задания', pvp: 'PvP', loot: 'Лут'};
const styles = {flex: 'Универсал', push: 'Ближний бой', range: 'Дистанция'};
const modes = {'': 'Авто', regular: 'Обычный', untar: 'UNTAR'};
const tiers = {budget: 'Бюджет', balanced: 'Баланс', meta: 'Мета'};
const views = {
  kits: ['Комплекты', 'loot'], guns: ['Сборки', 'weapon'], ammo: ['Патроны', 'ammo'],
  plates: ['Пластины', 'shield'], saved: ['Избранное', 'bookmark'],
};
const number = new Intl.NumberFormat('ru-RU', {maximumFractionDigits: 4});
const money = v => `${number.format(v)} ₽`;
const vendor = l => l.fleaLevel ? `${l.vendor} · ЧВК ур. ${l.fleaLevel}` : l.level ? `${l.vendor} LL${l.level}` : l.vendor;
const price = l => l.currency && !['RUB', '₽'].includes(l.currency)
  ? `${number.format(l.price)} ${l.currency}` : money(l.unit);
function loyalty(gun, kit) {
  let level = gun.level, flea = gun.lines.some(l => !l.level);
  for (const l of kit?.gear || []) {
    level = Math.max(level, l.level);
    if (!l.level) flea = true;
  }
  return [level && `LL${level}`, flea && 'Барахолка'].filter(Boolean).join(' + ');
}
const norm = s => s.toLowerCase().replace(/ё/g, 'е').replace(/[х×]/g, 'x').replace(/[^a-zа-я0-9]/g, '')
  .replace(/[акмрствн]/g, c => 'akmpctbh'['акмрствн'.indexOf(c)]);

// A share contains only a preset and the public market parameters, never the current URL.
function route(f, gun, weapons = false) {
  return '#arsenal?' + new URLSearchParams({
    ...(gun && {gun}), ...(weapons && {view: 'guns'}),
    map: f.map, budget: f.budget, level: f.level, flea: Number(f.flea), mode: f.mode, style: f.style, task: f.task,
  });
}

export function createArsenal(root, account, {
  api, el, icon, button, tool, options, label, badge, row, small, text, external, notify, show, copyCode,
}) {
  const favoritesKey = `eft.arsenal.${account}`;
  const checked = new Set();
  const tabs = el('div', 'arm-tabs');
  const stamp = el('div', 'arm-stamp');
  const filterBar = el('form', 'panel arm-filters');
  const filterSummary = el('span');
  const filterButton = button('', null, () => {
    filterBar.classList.toggle('expanded');
    updateSummary();
  }, 'arm-adjust');
  const filterAction = el('strong');
  filterButton.append(filterSummary, filterAction);
  const warnings = el('div', 'stack arm-warnings');
  const content = el('div', 'stack arm-content');
  const refresh = tool('Пересчитать по текущим ценам', 'refresh', () => load(true));
  const library = {query: '', tier: '', level: '', count: 12};
  const ammo = {query: '', group: '', sort: 'pen', asc: false};
  const plates = {query: '', group: '', sort: 'class', asc: false};
  let maps, season, filter, result, resultKey, request, error, selected = '', view = 'kits', listScroll = 0;
  let loadedAt = 0;
  let favorites = [];
  try { favorites = JSON.parse(localStorage.getItem(favoritesKey)) || []; }
  catch { notify('Избранное этого браузера недоступно.'); }

  for (const [id, [title, glyph]] of Object.entries(views)) {
    const b = button(title, glyph, () => browse(id));
    b.dataset.view = id;
    tabs.append(b);
  }
  const favoriteCount = small('', 'mono');
  tabs.lastElementChild.append(favoriteCount);
  root.append(el('div', 'arm-head', el('h1', '', 'Арсенал'), tabs, row(stamp, refresh)), filterButton, filterBar, warnings, content);

  function updateSummary() {
    const expanded = filterBar.classList.contains('expanded');
    filterButton.setAttribute('aria-expanded', String(expanded));
    filterAction.textContent = expanded ? 'Свернуть' : 'Изменить';
    filterSummary.textContent = `${tasks[filter.task]} · ${styles[filter.style]} · LL${filter.level} · ${filter.budget ? money(filter.budget) : 'без лимита'}${filter.flea ? ' · барахолка' : ''}`;
  }

  function open(nextMaps, raidMap, seasonID, hash) {
    // Polls re-enter here; only a new link or season may replace an active workspace.
    const changed = filter && season !== seasonID;
    if (filter && !hash && !changed) {
      if (result && Date.now() - loadedAt >= 15 * 60 * 1000 && !selected && !filterBar.contains(document.activeElement)) load(true);
      return;
    }
    maps = nextMaps;
    season = seasonID;
    if (!filter) {
      filter = {map: maps.has(raidMap) ? raidMap : 'customs', budget: 250000, level: 2, flea: false, mode: '', task: 'quest', style: 'flex'};
      hash ||= location.hash;
    }
    if (hash?.startsWith('#arsenal')) {
      const p = new URLSearchParams(hash.slice('#arsenal?'.length));
      selected = p.get('gun') || '';
      view = p.get('view') === 'guns' ? 'guns' : 'kits';
      listScroll = 0;
      const next = {...filter};
      if (maps.has(p.get('map'))) next.map = p.get('map');
      for (const [key, choices] of Object.entries({mode: modes, style: styles, task: tasks})) {
        if (Object.hasOwn(choices, p.get(key))) next[key] = p.get(key);
      }
      if (/^[1-4]$/.test(p.get('level'))) next.level = Number(p.get('level'));
      if (/^\d+$/.test(p.get('budget')) && Number(p.get('budget')) <= 10000000) next.budget = Number(p.get('budget'));
      if (p.has('flea')) next.flea = p.get('flea') === '1';
      filter = next;
    }
    buildFilters();
    load(changed);
  }

  function buildFilters() {
    const map = options(Object.fromEntries(Array.from(maps, ([id, m]) => [id, m.name])), 'Локация', filter.map);
    const task = options(tasks, 'Цель рейда', filter.task);
    const style = options(styles, 'Стиль', filter.style);
    const mode = options(modes, 'Экономика', filter.mode);
    const budget = Object.assign(el('input', 'mono'), {type: 'number', inputMode: 'numeric', min: 0, max: 10000000,
      value: filter.budget, required: true, title: 'От 0 до 10 000 000 ₽. Ноль — без ограничения.'});
    const flea = Object.assign(el('input'), {type: 'checkbox', checked: filter.flea});
    const levels = el('div', 'arm-levels');
    let level = filter.level;
    for (let n = 1; n <= 4; n++) {
      const b = button('LL' + n, null, () => { level = n; apply(); });
      b.setAttribute('aria-pressed', String(n === level));
      levels.append(b);
    }
    function apply() {
      if (!filterBar.reportValidity()) return;
      const next = {map: map.value, budget: budget.valueAsNumber, level, flea: flea.checked, mode: mode.value, task: task.value, style: style.value};
      if (route(next) === route(filter)) return;
      filter = next;
      for (const b of levels.children) b.setAttribute('aria-pressed', String(b === levels.children[level - 1]));
      if (location.hash.startsWith('#arsenal')) history.replaceState(null, '', route(filter, '', view === 'guns'));
      load();
    }
    filterBar.onchange = apply;
    filterBar.onsubmit = e => { e.preventDefault(); apply(); };
    filterBar.replaceChildren(label('Локация', map), label('Цель рейда', task), label('Стиль', style),
      label('Бюджет, ₽ · 0 без лимита', budget), el('div', 'stack arm-ll', small('Торговцы до'), levels),
      label('Экономика', mode), el('label', 'checkbox arm-flea', flea, 'Барахолка'));
  }

  async function load(force = false) {
    const key = route(filter);
    // The response resolves auto mode and may disable flea, so deduplicate by the request.
    if (!force && (request?.key === key || (result && resultKey === key))) return render();
    request?.controller.abort();
    const controller = new AbortController();
    request = {key, controller};
    result = null;
    error = '';
    refresh.disabled = true;
    stamp.replaceChildren(small('Запрашиваем цены…'));
    render();
    try {
      const data = await api('arsenal', filter, controller.signal);
      if (controller.signal.aborted || !data) return;
      result = data;
      loadedAt = Date.now();
      resultKey = key;
      const flea = filterBar.querySelector('[type=checkbox]');
      flea.disabled = data.noFlea;
      flea.checked = data.filter.flea;
      if (filter.flea !== data.filter.flea) {
        filter = {...filter, flea: data.filter.flea};
        resultKey = route(filter);
      }
      const date = new Date(data.updated).toLocaleString('ru-RU', {dateStyle: 'short', timeStyle: 'short'});
      stamp.replaceChildren(small(`${modes[data.mode]} · ${data.patch ? `патч ${data.patch}` : 'патч не указан'}`),
        small(`Tarkov.dev · данные на ${date}`));
    } catch (err) {
      if (controller.signal.aborted) return;
      error = err.message;
      stamp.replaceChildren();
    }
    request = null;
    refresh.disabled = false;
    render();
  }

  function browse(id, restore = false) {
    selected = '';
    view = id;
    if (location.hash.startsWith('#arsenal')) history.replaceState(null, '', route(filter, '', view === 'guns'));
    render();
    window.scrollTo(0, restore ? listScroll : 0);
  }

  function details(id) {
    listScroll = window.scrollY;
    selected = id;
    history.replaceState(null, '', route(filter, id, view === 'guns'));
    render();
    window.scrollTo(0, 0);
  }

  function render() {
    favoriteCount.textContent = favorites.length || '';
    for (const b of tabs.children) b.setAttribute('aria-pressed', String(view === b.dataset.view));
    filterBar.hidden = Boolean(selected) || view === 'saved';
    filterButton.hidden = filterBar.hidden || view !== 'kits';
    if (!filterButton.hidden) updateSummary();
    filterBar.classList.toggle('compact', view !== 'kits');
    filterBar.classList.toggle('weapons', view === 'guns');
    warnings.replaceChildren();
    content.replaceChildren();
    if (!selected && view === 'saved') return renderFavorites();
    if (selected) content.append(el('div', 'heading arm-return',
      button('К списку · ' + views[view][0], 'back', () => browse(view, true), 'link'),
      result?.guns.some(g => g.id === selected) ? button('К закупке', 'down', () => content.querySelector('.arm-shopping').scrollIntoView(), 'link arm-jump') : null));
    if (error) return content.append(text(error, 'error'), row(button('Повторить', 'refresh', () => load())));
    if (!result) return content.append(text('Сверяем цены и совместимость…', 'callout'));
    if (result.notice) warnings.append(text(result.notice, 'callout ochre'));
    if (selected) {
      const gun = result.guns?.find(g => g.id === selected);
      if (!gun) return content.append(text('Эта сборка больше недоступна с указанными параметрами. Проверьте уровень торговцев и цены.', 'callout ochre'));
      return renderDetails(gun, result.kits?.find(k => k.gun.id === selected));
    }
    if (view === 'guns') return renderGuns();
    if (view === 'ammo' || view === 'plates') return compare(view === 'ammo');
    const kits = result.kits || [];
    content.append(el('div', 'heading arm-intro', el('h2', '', icon('target'), 'В рейд · ' + maps.get(filter.map).name), share('', 'Комплекты на рейд')));
    if (kits.length) content.append(el('div', 'arm-grid', ...kits.map((k, i) => card(k.gun, k, i + 1))));
    else content.append(el('div', 'panel', text('Полного комплекта с такими условиями нет.'),
      small('Попробуйте поднять уровень торговцев или укажите 0 в бюджете, чтобы снять лимит.'),
      row(button('Посмотреть оружие отдельно', 'weapon', () => browse('guns')))));
  }

  function share(id, title, weapons = false) {
    const url = location.origin + '/' + route(result.filter, id, weapons);
    const copy = button('Ссылка', 'copy', async () => {
      try { await navigator.clipboard.writeText(url); notify('Ссылка скопирована'); }
      catch { show('Ссылка на сборку', copyCode('Копировать', url)); }
    });
    const telegram = external('https://t.me/share/url?' + new URLSearchParams({url, text: `${title} · ${maps.get(filter.map).name}`}), 'Telegram');
    return el('div', 'row arm-share', copy, telegram);
  }

  function save(list) {
    try { localStorage.setItem(favoritesKey, JSON.stringify(list)); }
    catch { notify('Браузер не разрешил сохранить избранное.'); return false; }
    favorites = list;
    favoriteCount.textContent = list.length || '';
    return true;
  }

  function bookmark(gun) {
    const hash = route(filter, gun.id);
    const b = tool('Избранное', 'bookmark', () => {
      const add = !favorites.some(f => f.hash === hash);
      const list = add ? [{hash, filter, gun: gun.id, title: gun.title, tier: gun.tier}, ...favorites] : favorites.filter(f => f.hash !== hash);
      if (!save(list)) return;
      update(add);
      notify(add ? 'Сборка и условия сохранены в этом браузере' : 'Сборка удалена из избранного');
    }, 'arm-bookmark');
    function update(on) {
      b.title = on ? 'Убрать из избранного' : 'Сохранить сборку и условия';
      b.setAttribute('aria-label', b.title);
      b.setAttribute('aria-pressed', String(on));
    }
    update(favorites.some(f => f.hash === hash));
    return b;
  }

  function describe(f, weaponOnly = false) {
    const market = [styles[f.style], `до LL${f.level}`, f.flea ? 'с барахолкой' : 'без барахолки', modes[f.mode]];
    if (weaponOnly) return ['Только оружие', ...market].join(' · ');
    return [maps.get(f.map)?.name, tasks[f.task], ...market, f.budget ? `до ${money(f.budget)}` : 'без лимита'].join(' · ');
  }

  function renderFavorites() {
    if (!favorites.length) return content.append(el('div', 'panel', text('Здесь будут сборки, отмеченные закладкой.'),
      small('Условия подбора сохраняются в этом браузере для вашего профиля.'),
      row(button('К сборкам', 'weapon', () => browse('guns')))));
    content.append(small('Сохранено в этом браузере. Состав и цены зависят от доступных предложений.'));
    for (const item of favorites) {
      const go = button('Открыть', 'arrow', () => {
        listScroll = window.scrollY;
        filter = item.filter;
        selected = item.gun;
        history.replaceState(null, '', route(filter, selected));
        buildFilters();
        load();
        window.scrollTo(0, 0);
      });
      content.append(el('article', 'panel arm-saved', el('div', 'stack', el('h3', '', item.title, ' · ', tiers[item.tier]),
        small(describe(item.filter))), row(go, tool('Удалить из избранного', 'cross', () => {
          if (save(favorites.filter(x => x !== item))) render();
        }))));
    }
  }

  function photo(gun) {
    const fallback = el('div', 'arm-no-photo', icon('weapon'), small('Изображение недоступно'));
    const box = el('div', 'arm-photo', small('Базовый вид'));
    if (!gun.image) { box.append(fallback); return box; }
    const img = Object.assign(el('img'), {loading: 'lazy', decoding: 'async', referrerPolicy: 'no-referrer', alt: gun.title});
    img.onerror = () => img.replaceWith(fallback);
    img.src = gun.image;
    box.append(img);
    return box;
  }

  function specs(gun) {
    const spec = (label, value) => el('div', '', small(label), el('strong', 'mono', value));
    return el('div', 'arm-stats', spec('Отдача В / Г', `${gun.vertical} / ${gun.horizontal}`),
      spec('Эргономика', number.format(gun.ergo)), spec('Выстр. / мин', gun.rpm || '—'));
  }

  function subtitle(gun, kit) {
    return [tiers[gun.tier], loyalty(gun, kit), gun.caliber, styles[gun.style]].filter(Boolean).join(' · ');
  }

  function identity(gun, rank, kit) {
    return el('div', 'arm-identity', rank && el('strong', 'arm-rank', '0' + rank),
      el('div', '', el('h3', '', gun.title), small(subtitle(gun, kit))),
      bookmark(gun));
  }

  function card(gun, kit, rank) {
    const footer = el('div', 'heading arm-price', el('div', '', small(kit ? 'Весь комплект' : 'Оружие с обвесом'),
      el('strong', 'mono', money(kit?.total ?? gun.total))), button(kit ? 'К закупке' : 'Состав', 'list', () => details(gun.id), rank === 1 ? 'primary' : ''));
    return el('article', 'panel arm-card', identity(gun, rank, kit), photo(gun), specs(gun),
      kit && text(kit.reason, 'arm-reason'), kit && small(kit.gear.map(l => `${l.short || l.name}${l.count > 1 ? ' ×' + l.count : ''}`).join(' · '), 'arm-gear'), footer);
  }

  function search(state, placeholder, update) {
    const field = Object.assign(el('input'), {type: 'search', placeholder, value: state.query, maxLength: 80});
    field.setAttribute('aria-label', placeholder);
    field.oninput = () => { state.query = field.value; update(); };
    return field;
  }

  function renderGuns() {
    const tier = options({'': 'Все сборки', ...tiers}, 'Тип сборки', library.tier);
    const levels = {'': 'Все уровни'};
    for (let n = 1; n <= filter.level; n++) levels[n] = `Точно LL${n}`;
    if (result.filter.flea) levels.flea = 'Барахолка';
    if (!Object.hasOwn(levels, library.level)) library.level = '';
    const level = options(levels, 'Уровень сборки', library.level);
    const grid = el('div', 'arm-grid');
    const count = badge('', 'brass');
    const more = button('Ещё', 'down', () => { library.count += 12; fill(); });
    const update = () => { library.tier = tier.value; library.level = level.value; library.count = 12; fill(); };
    tier.onchange = level.onchange = update;
    const query = search(library, 'Оружие или калибр', update);
    content.append(el('div', 'row arm-search', query, tier, level, count),
      row(small('Мета — расчёт по доступным деталям, не рейтинг игроков. Сверить на TarkovKit:'),
        external('https://tarkovkit.com/en/builds/best', 'Мета'), external('https://tarkovkit.com/en/builds/early-wipe', 'Начало вайпа')),
      grid, more);
    function fill() {
      const q = norm(library.query);
      const list = (result.guns || []).filter(g => (!tier.value || g.tier === tier.value) &&
        (!level.value || (level.value === 'flea' ? g.lines.some(l => !l.level) : g.level === Number(level.value))) &&
        (!q || norm(`${g.title} ${g.caliber} ${g.lines[0].name} ${g.lines[0].short} ${g.source.split('/').pop()}`).includes(q)));
      count.textContent = list.length;
      grid.replaceChildren(...list.slice(0, library.count).map(g => card(g)));
      if (!list.length) grid.append(text(tier.value === 'meta' && filter.level < 3 && !filter.flea
        ? 'Для метовых сборок выберите LL3–4 или включите барахолку, если она доступна.'
        : 'Нет сборок. Измените поиск, уровень торговцев или доступ к барахолке.', 'callout'));
      more.hidden = list.length <= library.count;
      if (!more.hidden) more.replaceChildren(icon('down'), `Показать ещё · осталось ${list.length - library.count}`);
    }
    fill();
  }

  function renderDetails(gun, kit) {
    const headline = identity(gun, null, kit);
    const reason = kit && text(kit.reason, 'arm-reason');
    const sharing = el('div');
    const left = el('article', 'panel arm-card', headline, photo(gun), specs(gun), reason, sharing);
    left.append(row(external(gun.source, 'База на Tarkov.dev'), external(gun.guide, 'Сверить в TarkovKit')),
      small('Характеристики расчётные. Отдача: вертикальная / горизонтальная.'));
    if (gun.remove?.length) left.append(el('h2', '', 'Снять с базы'), text(gun.remove.join(' · '), 'arm-reason'));
    if (gun.included?.length) left.append(el('details', '', el('summary', '', `Уже в комплекте · ${gun.included.length}`),
      text(gun.included.join(' · '), 'arm-gear')));
    const shopping = el('section', 'panel arm-shopping');
    const conditions = small('');
    content.append(conditions, el('div', 'arm-detail', left, shopping));
    function list(withGear) {
      const total = withGear ? kit.total : gun.total;
      conditions.textContent = describe(result.filter, !withGear);
      if (reason) reason.hidden = !withGear;
      headline.querySelector('small').textContent = subtitle(gun, withGear ? kit : null);
      sharing.replaceChildren(share(gun.id, gun.title, !withGear));
      const lines = withGear ? gun.lines.concat(kit.gear) : gun.lines;
      const key = l => `${gun.id}/${l.slot}/${l.id}/${l.count}`;
      const progress = el('strong', 'mono');
      const rest = small('', 'mono');
      const reset = tool('Снять отметки', 'refresh', () => {
        for (const l of lines) checked.delete(key(l));
        list(withGear);
      });
      function recount() {
        let count = 0, balance = total;
        for (const l of lines) if (checked.has(key(l))) { count++; balance -= l.unit * l.count; }
        progress.textContent = `Готово ${count}/${lines.length}`;
        rest.textContent = `Осталось ${money(balance)}`;
        reset.disabled = !count;
      }
      const heading = el('div', 'heading', el('h2', '', icon('list'), 'Закупка'), el('strong', 'mono', money(total)));
      shopping.replaceChildren(heading);
      if (kit) shopping.append(row(button('Весь комплект', 'loot', () => list(true), withGear ? 'checked' : ''),
        button('Только оружие', 'weapon', () => list(false), withGear ? '' : 'checked')));
      shopping.append(el('div', 'heading', progress, rest, reset));
      function group(name, items, subtotal) {
        shopping.append(el('div', 'heading arm-group', el('h2', '', name), small(money(subtotal), 'mono')));
        for (const l of items) {
          const box = Object.assign(el('input'), {type: 'checkbox', checked: checked.has(key(l))});
          box.onchange = () => { if (box.checked) checked.add(key(l)); else checked.delete(key(l)); recount(); };
          const line = el('label', 'arm-line', box, el('div', '', small(l.slot), el('strong', '', l.name),
            small(`${vendor(l)} · ${l.count} × ${price(l)}${l.limit ? ' · лимит ' + l.limit : ''}`)),
            el('strong', 'mono', money(l.unit * l.count)));
          const source = external(l.url, '');
          source?.setAttribute('aria-label', `${l.name} на Tarkov.dev`);
          const copy = tool('Скопировать название', 'copy', async () => {
            try { await navigator.clipboard.writeText(l.name); notify('Название скопировано'); }
            catch { show('Название для поиска', copyCode('Копировать', l.name)); }
          }, 'arm-copy');
          const entry = el('div', 'arm-entry', line, copy, source);
          if (l.alternatives?.length) {
            const other = el('details', '', el('summary', '', `Замены · ${l.alternatives.length}`));
            for (const a of l.alternatives) other.append(el('div', 'stack', external(a.url, a.name) || a.name,
              small(`${vendor(a)} · ${a.count} × ${price(a)} · ${money(a.count * a.unit)}`)));
            entry.append(other);
          }
          shopping.append(entry);
        }
      }
      group('Оружие и обвес', gun.lines, gun.total);
      if (withGear) group('Снаряжение', kit.gear, total - gun.total);
      recount();
    }
    list(Boolean(kit) && view !== 'guns');
  }

  function compare(isAmmo) {
    const state = isAmmo ? ammo : plates;
    const items = (isAmmo ? result.ammo : result.plates) || [];
    const group = isAmmo ? 'caliber' : 'class';
    const choices = {'': isAmmo ? 'Все калибры' : 'Все классы'};
    for (const v of [...new Set(items.map(l => l[group]))].sort()) choices[v] = isAmmo ? v : 'Класс ' + v;
    if (!Object.hasOwn(choices, state.group)) state.group = '';
    const picker = options(choices, isAmmo ? 'Калибр' : 'Класс защиты', state.group);
    picker.onchange = () => { state.group = picker.value; fill(); };
    const count = badge('', 'brass');
    const available = Object.assign(el('input'), {type: 'checkbox', checked: !!state.available});
    available.onchange = () => { state.available = available.checked; fill(); };
    const columns = isAmmo ? {name: 'Патрон', pen: 'Пробитие', damage: 'Урон', armorDamage: 'Урон броне, %', caliber: 'Калибр'}
      : {name: 'Пластина', class: 'Класс', durability: 'Прочность', weight: 'Вес, кг', material: 'Материал'};
    columns.unit = 'Цена, ₽';
    columns.vendor = 'Где купить';
    const header = el('tr');
    const body = el('tbody');
    const keys = Object.keys(columns);
    const fields = keys.slice(1);
    for (const [key, title] of Object.entries(columns)) {
      const b = button(title, null, () => {
        state.asc = state.sort === key ? !state.asc : ['name', 'unit', 'weight', 'vendor', 'caliber', 'material'].includes(key);
        state.sort = key;
        fill();
      });
      header.append(el('th', '', b));
    }
    function fill() {
      const q = norm(state.query);
      const list = items.filter(l => (!available.checked || l.unit > 0) && (!picker.value || String(l[group]) === picker.value) &&
        (!q || norm(`${l.name} ${l.short} ${l.caliber || l.material}`).includes(q)));
      count.textContent = list.length;
      const key = state.sort;
      const value = l => key === 'vendor' ? vendor(l) : l[key] ?? 0;
      list.sort((a, b) => {
        if ((key === 'unit' || key === 'vendor') && (!a.unit || !b.unit)) return Number(!a.unit) - Number(!b.unit);
        const x = value(a), y = value(b);
        return (state.asc ? 1 : -1) * (typeof x === 'string' ? x.localeCompare(y, 'ru') : x - y);
      });
      for (const [i, k] of keys.entries()) {
        header.children[i].setAttribute('aria-sort', k !== key ? 'none' : state.asc ? 'ascending' : 'descending');
      }
      body.replaceChildren();
      if (!list.length) body.append(el('tr', '', Object.assign(el('td', '', 'Нет совпадений по выбранным условиям.'), {colSpan: keys.length})));
      for (const l of list) {
        const tr = el('tr', '', el('td', '', external(l.url, l.name) || l.name));
        for (const k of fields) {
          let v = l[k] ?? 0;
          if (k === 'unit' && !l.unit) v = '—';
          if (k === 'vendor') v = l.unit ? vendor(l) : 'Нет предложения';
          if (k === 'damage' && l.projectiles > 1) v = `${v} × ${l.projectiles}`;
          tr.append(el('td', '', typeof v === 'number' ? number.format(v) : v));
        }
        body.append(tr);
      }
    }
    content.append(el('div', 'row arm-search', search(state, isAmmo ? 'Название патрона' : 'Название или материал', fill),
      picker, el('label', 'checkbox', available, 'Можно купить'), count),
      small(isAmmo ? 'Урон одного снаряда × число снарядов в выстреле. Цена за патрон. Сортировка по заголовкам.'
        : 'Цена за одну плиту. Совместимость с бронежилетом проверяйте отдельно. Сортировка по заголовкам.'),
      el('div', 'arm-table', el('table', '', el('thead', '', header), body)));
    fill();
  }

  return {open};
}
