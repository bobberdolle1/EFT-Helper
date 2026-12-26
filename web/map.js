const $ = id => document.getElementById(id);
const clamp = (n, low, high) => Math.min(high, Math.max(low, n));
const maxZoom = 16;

// Built-in fallback extract positions (0..100% on embedded Tarkov.dev maps)
// Used when backend Exit.hasPos is false so extracts remain clickable directly on the map.
const EXTRACT_COORDS = {
  'ground-zero': {
    'пункт мчс': [31, 6],
    'спуск в подвал в nakatani': [77, 94],
    'а-выход полицейский кордон': [77, 48],
    'проспект мира (сигнал)': [9, 18],
    'блокпост диких (совм.)': [69, 82],
  },
  'customs': {
    'перекресток': [97, 42],
    'трейлерный парк': [95, 13],
    'зб-1011': [7, 33],
    'старая заправка': [36, 24],
    'жд к резерву': [20, 96],
    'а-выход у общаги': [48, 94],
    'зб-1013': [45, 36],
    'проход через жд пути (сигнал)': [55, 58],
    'подвал котельной (совм.)': [30, 44],
  },
  'woods': {
    'окраины': [21, 94],
    'северный пост оон': [86, 62],
    'южный пост оон': [84, 89],
    'ворота вс рф': [61, 86],
    'а-выход на мосту': [80, 30],
    'зб-014': [15, 72],
    'зб-016': [74, 68],
    'проход у лэп (сигнал)': [5, 61],
    'мост дружбы (совм.)': [87, 77],
  },
  'factory': {
    'ворота 3': [3, 13],
    'ворота во дворе': [49, 44],
    'ворота 0': [9, 98],
    'ворота у медицинской палатки': [97, 66],
    'подвалы': [48, 69],
  },
  'interchange': {
    'кпп мчс': [89, 82],
    'выход на железной дороге': [12, 3],
    'а-выход у тэц': [88, 9],
    'безопасная комната': [58, 67],
    'тропа к реке (сигнал)': [68, 86],
    'лагерь диких (совм.)': [33, 52],
  },
  'shoreline': {
    'тоннель': [9, 72],
    'переход на маяк': [4, 15],
    'дорога на таможню': [88, 42],
    'жд-мост': [98, 69],
    'лодка на причале': [54, 95],
    'а-выход дорога на север': [66, 4],
    'тропа альпиниста': [42, 19],
    'путь контрабандиста (совм.)': [73, 17],
  },
  'lighthouse': {
    'южная дорога': [76, 82],
    'северный блокпост': [38, 1],
    'переход на берег': [84, 51],
    'тропа через перевал': [73, 54],
    'бронепоезд': [47, 7],
    'дорога к военной базе а-выход': [54, 21],
    'боковой тоннель (совм.)': [42, 41],
  },
  'reserve': {
    'д-2': [53, 72],
    'гермозатвор бункера': [39, 15],
    'бронепоезд': [25, 24],
    'канализационный люк': [42, 65],
    'спуск со скалы': [50, 88],
    'дикие места (совм.)': [83, 47],
  },
  'streets-of-tarkov': {
    'упавший кран': [18, 69],
    'место крушения': [2, 85],
    'разрушенный дом': [94, 78],
    'кпп у выставочного центра': [18, 24],
    'двор-колодец': [79, 96],
    'река в коллекторе': [98, 59],
    'лифт в стилобате': [35, 76],
    'а-выход такси на приморском': [54, 91],
    'улица климова (сигнал)': [97, 42],
    'подвал в pinewood (совм.)': [66, 44],
  },
  'labs': {
    'парковка': [25, 28],
    'ангар': [76, 56],
    'центральный лифт': [49, 53],
    'лифт медблока': [26, 77],
    'грузовой лифт': [52, 79],
    'вентиляционная шахта': [37, 65],
    'накопительный коллектор': [48, 86],
  },
  'terminal': {
    'катер «зубр» (сюжет)': [85, 86],
  },
  'end-of-the-line': {
    'западный туннель': [12, 40],
    'восточный коллектор': [76, 82],
    'терминал оон': [88, 40],
    'технические шахты': [27, 82],
  },
};

function normName(s) {
  return String(s || '').toLowerCase().replace(/ё/g, 'е').replace(/\s+/g, ' ').trim();
}

function exitCoords(mapId, exit) {
  if (exit.hasPos && Number.isFinite(exit.x) && Number.isFinite(exit.y)) {
    return [exit.x, exit.y];
  }
  const table = EXTRACT_COORDS[mapId];
  if (!table) return null;
  const key = normName(exit.name);
  if (table[key]) return table[key];
  for (const [k, coords] of Object.entries(table)) {
    if (key.includes(k) || k.includes(key)) return coords;
  }
  return null;
}

function formatAge(ts) {
  if (!ts) return '';
  const diff = Math.max(0, Math.floor(Date.now() / 1000 - ts));
  if (diff < 60) return `${diff}с`;
  if (diff < 3600) return `${Math.floor(diff / 60)}м`;
  return `${Math.floor(diff / 3600)}ч`;
}

// Compute pixel-space vertical label offsets to prevent nearby pin labels overlapping.
function staggerLabels(items) {
  const sorted = items
    .map((it, idx) => ({...it, idx, dy: 0}))
    .sort((a, b) => a.y - b.y || a.x - b.x);
  const placed = [];
  for (const item of sorted) {
    let dy = 0;
    const tries = [0, -24, 24, -48, 48, -72, 72];
    for (const candidate of tries) {
      const y = item.y + candidate;
      const clash = placed.some(p => Math.abs(p.x - item.x) < 150 && Math.abs(p.y - y) < 23);
      if (!clash) {
        dy = candidate;
        break;
      }
    }
    item.dy = dy;
    placed.push({x: item.x, y: item.y + dy});
  }
  const out = new Array(items.length).fill(0);
  for (const item of sorted) out[item.idx] = item.dy;
  return out;
}

export function createAtlas({place, select, list, external, selectExit, hoverExit}) {
  const root = $('atlas'), view = $('viewport'), image = $('terrain');
  const extractLayer = $('extract-layer'), gpsLayer = $('gps-layer'), markersLayer = $('markers');
  const pointers = new Map();
  let location, loaded = false, placing = false, dragged = false;
  let pins = [], exits = [], gpsList = [], myExits = [], meId = '';
  let showExtracts = true, showGps = true, activeFloor = '';
  let focusedExit = '';
  let width = 0, height = 0, left = 0, top = 0, zoom = 1, base = 0;

  function project() {
    if (!loaded || !base) return;
    const scale = base * zoom;
    const w = image.naturalWidth * scale, h = image.naturalHeight * scale;
    left = w < width ? (width - w) / 2 : clamp(left, width - w, 0);
    top = h < height ? (height - h) / 2 : clamp(top, height - h, 0);
    image.style.transform = `translate(${left}px, ${top}px) scale(${scale})`;

    // Project squad pins with collision staggering
    const visiblePins = activeFloor ? pins.filter(p => !p.floor || p.floor === activeFloor) : pins;
    const pinNodes = markersLayer.children;
    const pinCoords = [];
    for (let i = 0; i < visiblePins.length; i++) {
      const x = left + w * visiblePins[i].x / 100;
      const y = top + h * visiblePins[i].y / 100;
      const flip = x > width * 0.55;
      pinCoords.push({x, y, flip});
    }
    const offsets = staggerLabels(pinCoords);
    for (let i = 0; i < visiblePins.length && i < pinNodes.length; i++) {
      const node = pinNodes[i];
      const {x, y, flip} = pinCoords[i];
      node.style.transform = `translate(${x}px, ${y}px)`;
      node.classList.toggle('flip', flip);
      node.style.setProperty('--dy', `${offsets[i]}px`);
    }

    // Project interactive extract pins
    const exNodes = extractLayer.children;
    const compact = zoom < 1.35 && exNodes.length > 6;
    for (let i = 0; i < exNodes.length; i++) {
      const node = exNodes[i];
      const px = Number(node.dataset.x), py = Number(node.dataset.y);
      const x = left + w * px / 100;
      const y = top + h * py / 100;
      node.style.transform = `translate(${x}px, ${y}px)`;
      node.classList.toggle('flip', x > width * 0.58);
      node.classList.toggle('compact', compact);
    }

    // Project live GPS player markers
    const gpsNodes = gpsLayer.children;
    for (let i = 0; i < gpsNodes.length; i++) {
      const node = gpsNodes[i];
      const px = Number(node.dataset.x), py = Number(node.dataset.y);
      const x = left + w * px / 100;
      const y = top + h * py / 100;
      node.style.transform = `translate(${x}px, ${y}px)`;
      node.classList.toggle('flip', x > width * 0.58);
    }

    $('zoom-in').disabled = zoom === maxZoom;
    $('zoom-out').disabled = zoom === 1;
  }

  function fit(reset = false) {
    if (!loaded || !view.clientWidth || !view.clientHeight || !image.naturalWidth) return;
    const cx = reset || !base ? 0.5 : (width / 2 - left) / (image.naturalWidth * base * zoom);
    const cy = reset || !base ? 0.5 : (height / 2 - top) / (image.naturalHeight * base * zoom);
    width = view.clientWidth;
    height = view.clientHeight;
    base = Math.min(width / image.naturalWidth, height / image.naturalHeight);
    if (reset) zoom = 1;
    left = width / 2 - image.naturalWidth * base * zoom * cx;
    top = height / 2 - image.naturalHeight * base * zoom * cy;
    project();
  }

  function scaleAt(factor, x = width / 2, y = height / 2) {
    const next = clamp(zoom * factor, 1, maxZoom);
    left = x - (x - left) * next / zoom;
    top = y - (y - top) * next / zoom;
    zoom = next;
    project();
  }

  function setPlacing(on) {
    placing = on;
    $('pin-help').hidden = !on;
    $('placing').setAttribute('aria-pressed', String(on));
    view.classList.toggle('placing', on);
    if (on) view.focus({preventScroll: true});
  }

  function mark(x, y) {
    if (!loaded || !base) return;
    const px = 100 * (x - left) / (base * zoom * image.naturalWidth);
    const py = 100 * (y - top) / (base * zoom * image.naturalHeight);
    if (px < 0 || px > 100 || py < 0 || py > 100) return;
    setPlacing(false);
    place(Math.round(px * 10) / 10, Math.round(py * 10) / 10, activeFloor);
  }

  function expand(on) {
    root.classList.toggle('expanded', on);
    document.body.classList.toggle('map-open', on);
    $('expand-icon').setAttribute('href', on ? '#cross' : '#expand');
    $('expand-map').title = on ? 'Свернуть карту' : 'Развернуть карту';
    if (on) view.focus({preventScroll: true});
  }

  $('zoom-in').onclick = () => scaleAt(1.5);
  $('zoom-out').onclick = () => scaleAt(1 / 1.5);
  $('reset-map').onclick = () => fit(true);
  $('placing').onclick = () => setPlacing(!placing);
  $('pins-open').onclick = list;
  $('expand-map').onclick = () => expand(!root.classList.contains('expanded'));

  $('toggle-extracts').onclick = () => {
    showExtracts = !showExtracts;
    $('toggle-extracts').setAttribute('aria-pressed', String(showExtracts));
    extractLayer.hidden = !showExtracts;
  };
  $('toggle-gps').onclick = () => {
    showGps = !showGps;
    $('toggle-gps').setAttribute('aria-pressed', String(showGps));
    gpsLayer.hidden = !showGps;
  };

  document.addEventListener('keydown', e => {
    if (e.key !== 'Escape' || $('modal').open || $('quick-search').open) return;
    if (placing) setPlacing(false);
    else if (root.classList.contains('expanded')) expand(false);
  });

  view.onkeydown = e => {
    if (!loaded || e.target !== view) return;
    switch (e.key) {
      case 'ArrowUp': top += 60; break;
      case 'ArrowDown': top -= 60; break;
      case 'ArrowLeft': left += 60; break;
      case 'ArrowRight': left -= 60; break;
      case '+': case '=': scaleAt(1.5); break;
      case '-': scaleAt(1 / 1.5); break;
      case 'Enter': if (placing) mark(width / 2, height / 2); break;
      default: return;
    }
    e.preventDefault();
    if (e.key.startsWith('Arrow')) project();
  };

  view.addEventListener('wheel', e => {
    if (!loaded || e.ctrlKey) return;
    e.preventDefault();
    const r = view.getBoundingClientRect();
    scaleAt(Math.exp(-clamp(e.deltaY * (e.deltaMode ? 30 : 1), -160, 160) / 400), e.clientX - r.left, e.clientY - r.top);
  }, {passive: false});

  view.addEventListener('pointermove', e => {
    if (!loaded || !base) return;
    const r = view.getBoundingClientRect();
    const px = 100 * (e.clientX - r.left - left) / (base * zoom * image.naturalWidth);
    const py = 100 * (e.clientY - r.top - top) / (base * zoom * image.naturalHeight);
    if (px >= 0 && px <= 100 && py >= 0 && py <= 100) {
      $('map-telemetry').textContent = `X:${px.toFixed(0).padStart(2, '0')} Y:${py.toFixed(0).padStart(2, '0')}`;
    }
  });

  view.onpointerdown = e => {
    if (!loaded || e.button !== 0 || e.target.closest('button')) return;
    const r = view.getBoundingClientRect();
    const x = e.clientX - r.left, y = e.clientY - r.top;
    dragged = pointers.size > 0;
    pointers.set(e.pointerId, {x, y, startX: x, startY: y});
    view.setPointerCapture(e.pointerId);
  };
  view.onpointermove = e => {
    const p = pointers.get(e.pointerId);
    if (!p) return;
    const r = view.getBoundingClientRect();
    const x = e.clientX - r.left, y = e.clientY - r.top;
    if (Math.hypot(x - p.startX, y - p.startY) > 5) dragged = true;
    if (!dragged) return;
    if (pointers.size === 2) {
      const other = [...pointers.values()].find(point => point !== p);
      const before = Math.hypot(other.x - p.x, other.y - p.y);
      const after = Math.hypot(other.x - x, other.y - y);
      left += (x - p.x) / 2;
      top += (y - p.y) / 2;
      scaleAt(after / Math.max(1, before), (x + other.x) / 2, (y + other.y) / 2);
    } else {
      left += x - p.x;
      top += y - p.y;
      project();
    }
    p.x = x; p.y = y;
  };
  view.onpointerup = e => {
    const p = pointers.get(e.pointerId);
    pointers.delete(e.pointerId);
    if (p && !dragged && placing) mark(p.x, p.y);
  };
  view.onlostpointercapture = e => pointers.delete(e.pointerId);

  const message = $('map-message');
  function unavailable(text) {
    view.hidden = $('tools').hidden = true;
    message.hidden = false;
    message.replaceChildren(text);
    const link = external(location.url, 'Открыть внешнюю карту');
    if (link) message.append(link);
  }
  image.onerror = () => {
    if (location?.id === 'end-of-the-line' && !image.src.endsWith('/maps/end-of-the-line.svg')) {
      image.src = '/maps/end-of-the-line.svg';
      return;
    }
    if (location?.image) unavailable('Не удалось загрузить карту. Метки недоступны.');
  };
  image.onload = () => {
    loaded = true;
    message.hidden = true;
    view.hidden = $('tools').hidden = false;
    fit(true);
  };
  new ResizeObserver(() => fit(!base)).observe(view);

  function renderFloors(map) {
    const bar = $('floor-bar');
    const floors = map.floors || [];
    if (floors.length < 2) {
      activeFloor = '';
      bar.hidden = true;
      bar.replaceChildren();
      return;
    }
    if (activeFloor && !floors.includes(activeFloor)) activeFloor = '';
    const choices = [{value: '', label: 'Все'}, ...floors.map(f => ({value: f, label: f}))];
    bar.hidden = false;
    bar.replaceChildren(...choices.map(({value, label}) => {
      const b = document.createElement('button');
      b.type = 'button';
      b.textContent = label;
      b.setAttribute('aria-pressed', String(value === activeFloor));
      b.onclick = () => {
        activeFloor = value;
        renderFloors(map);
        renderPins();
        renderGps();
        project();
      };
      return b;
    }));
  }

  function renderPins() {
    const visible = activeFloor ? pins.filter(p => !p.floor || p.floor === activeFloor) : pins;
    $('pins-count').textContent = pins.length;
    $('pins-open').disabled = !pins.length;
    markersLayer.replaceChildren(...visible.map((pin, i) => {
      const marker = document.createElement('button');
      marker.type = 'button';
      const name = document.createElement('span');
      name.textContent = pin.floor ? `[${pin.floor}] ${pin.label}` : pin.label;
      marker.className = 'marker' + (pin.kind ? ` kind-${pin.kind}` : '');
      marker.append(String(i + 1), name);
      marker.title = pin.label;
      marker.onclick = () => select(pin);
      return marker;
    }));
  }

  function renderExtracts() {
    if (!location) return;
    const nodes = [];
    for (const ex of exits) {
      const coords = exitCoords(location.id, ex);
      if (!coords) continue;
      const b = document.createElement('button');
      b.type = 'button';
      const isMine = myExits.includes(ex.name);
      const cls = ['extract-pin'];
      if (ex.verdict === 'yes') cls.push('yes');
      else if (ex.verdict === 'no' || ex.closed) cls.push('no');
      else if (ex.kind === 'un') cls.push('un');
      if (isMine) cls.push('mine');
      if (focusedExit === ex.name) cls.push('focused');
      b.className = cls.join(' ');
      b.dataset.x = String(coords[0]);
      b.dataset.y = String(coords[1]);
      b.dataset.exit = ex.name;
      b.title = `${ex.name} — ${ex.reason || ex.verdict}. Клик: подтвердить/снять`;
      const tag = document.createElement('span');
      tag.textContent = ex.name;
      b.append(tag);
      b.onclick = () => selectExit?.(ex);
      b.onmouseenter = () => hoverExit?.(ex.name);
      b.onmouseleave = () => hoverExit?.('');
      nodes.push(b);
    }
    extractLayer.replaceChildren(...nodes);
    extractLayer.hidden = !showExtracts;
  }

  function renderGps() {
    const now = Date.now() / 1000;
    const visible = gpsList.filter(p => p.hasMapXY && (!location || !p.map || p.map === location.id));
    $('gps-count').textContent = String(visible.length);
    const nodes = visible.map(pos => {
      const b = document.createElement('button');
      b.type = 'button';
      const stale = pos.updatedAt && (now - pos.updatedAt > 180);
      b.className = 'gps-marker' + (pos.playerId === meId ? ' me' : '') + (stale ? ' stale' : '');
      b.dataset.x = String(clamp(pos.mapX, 0, 100));
      b.dataset.y = String(clamp(pos.mapY, 0, 100));

      const cone = document.createElement('div');
      cone.className = 'gps-cone';
      const yaw = Number.isFinite(pos.yaw) ? pos.yaw : 0;
      const svgNS = 'http://www.w3.org/2000/svg';
      const svg = document.createElementNS(svgNS, 'svg');
      svg.setAttribute('viewBox', '-24 -24 48 48');
      const g = document.createElementNS(svgNS, 'g');
      g.setAttribute('transform', `rotate(${yaw})`);
      const path = document.createElementNS(svgNS, 'path');
      path.setAttribute('d', 'M0,0 L-10,-22 A24,24 0 0,1 10,-22 Z');
      path.setAttribute('fill', pos.playerId === meId ? 'rgba(199,185,156,0.34)' : 'rgba(140,194,94,0.30)');
      path.setAttribute('stroke', pos.playerId === meId ? '#c7b99c' : '#8cc25e');
      path.setAttribute('stroke-width', '1');
      g.append(path);
      svg.append(g);
      cone.append(svg);

      const dot = document.createElement('div');
      dot.className = 'gps-dot';

      const lbl = document.createElement('div');
      lbl.className = 'gps-label';
      const floorStr = pos.floor ? ` [${pos.floor}]` : '';
      const age = formatAge(pos.updatedAt);
      lbl.textContent = `${pos.name || pos.playerId}${floorStr}${age ? ` · ${age}` : ''}`;

      b.title = `${pos.name || pos.playerId} · X:${pos.x?.toFixed?.(0) ?? '?'} Z:${pos.z?.toFixed?.(0) ?? '?'} · ${Math.round(yaw)}°`;
      b.append(cone, dot, lbl);
      b.onclick = () => focusPoint(clamp(pos.mapX, 0, 100), clamp(pos.mapY, 0, 100));
      return b;
    });
    gpsLayer.replaceChildren(...nodes);
    gpsLayer.hidden = !showGps;
  }

  function highlightExit(name) {
    focusedExit = name || '';
    for (const node of extractLayer.children) {
      node.classList.toggle('focused', Boolean(focusedExit && node.dataset.exit === focusedExit));
    }
  }

  function focusPoint(px, py) {
    if (!loaded || !base) return;
    zoom = Math.max(2.2, zoom);
    left = width / 2 - px * image.naturalWidth * base * zoom / 100;
    top = height / 2 - py * image.naturalHeight * base * zoom / 100;
    project();
    view.focus();
    view.scrollIntoView({block: 'center'});
  }

  function focusExit(exit) {
    if (!location) return;
    const coords = exitCoords(location.id, exit);
    if (coords) {
      highlightExit(exit.name);
      focusPoint(coords[0], coords[1]);
    }
  }

  function update(map, nextPins, opts = {}) {
    const mapChanged = !location || location.id !== map.id || location.image !== map.image;
    if (mapChanged) {
      location = map;
      activeFloor = '';
      setPlacing(false);
      expand(false);
      pointers.clear();
      loaded = false;
      base = 0;
      const link = external(map.url, map.name);
      $('map-link').hidden = !link;
      if (link) $('map-link').href = link.href;
      view.hidden = $('tools').hidden = true;
      message.hidden = false;
      message.textContent = 'ЗАГРУЗКА ТАКТИЧЕСКОЙ СХЕМЫ…';
      image.alt = map.name;
      const src = map.image || (map.id === 'end-of-the-line' ? '/maps/end-of-the-line.svg' : '');
      if (src) image.src = src;
      else {
        image.removeAttribute('src');
        unavailable('Для этой локации доступна только внешняя карта.');
      }
      renderFloors(map);
    }

    pins = nextPins || [];
    exits = opts.exits || [];
    myExits = opts.myExits || [];
    gpsList = opts.positions || [];
    meId = opts.meId || '';

    renderPins();
    renderExtracts();
    renderGps();
    if (loaded && base) project();
  }

  // Refresh GPS age labels every 15s without forcing full re-render
  setInterval(() => {
    if (gpsList.length && loaded) {
      renderGps();
      project();
    }
  }, 15000);

  return {update, focus: pin => focusPoint(pin.x, pin.y), focusExit, highlightExit};
}
