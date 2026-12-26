import {atlasData} from './atlas-data.js';

const $ = id => document.getElementById(id);
const clamp = (n, low, high) => Math.min(high, Math.max(low, n));
const maxZoom = 16;
const margin = 19;
const age = ts => {
  const seconds = Math.max(0, Math.floor(Date.now() / 1000 - ts));
  return seconds < 60 ? `${seconds} с` : seconds < 3600 ? `${Math.floor(seconds / 60)} мин` : `${Math.floor(seconds / 3600)} ч`;
};

export function createAtlas({place, select, list, external, selectExit, hoverExit, locate, fieldReport, notify}) {
  const root = $('atlas'), view = $('viewport'), image = $('terrain'), surface = $('surface');
  const floor = $('floor-bar'), overlay = $('floor-image'), message = $('map-message');
  const extractLayer = $('extract-layer'), gpsLayer = $('gps-layer'), markersLayer = $('markers');
  const routeLayer = document.createElement('div'), routeCaption = document.createElement('div');
  const routeLine = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  const order = document.createElementNS(routeLine.namespaceURI, 'path');
  const visited = document.createElementNS(routeLine.namespaceURI, 'path');
  visited.classList.add('visited');
  routeLine.setAttribute('viewBox', '0 0 100 100');
  routeLine.setAttribute('preserveAspectRatio', 'none');
  routeLine.setAttribute('aria-hidden', 'true');
  routeLine.classList.add('route-line');
  routeLine.append(visited, order);
  routeLayer.className = 'route-layer';
  routeLayer.hidden = true;
  routeCaption.className = 'route-caption';
  routeCaption.setAttribute('role', 'status');
  surface.after(routeLine);
  view.append(routeLayer);
  let route = [], focusedStop;
  const pointers = new Map();
  let location, data, loaded = false, placing = false, dragged = false;
  let pins = [], exits = [], positions = [], myExits = [], meId;
  let activeFloor = '', focusedExit = '', selectedLandmark;
  let width = 0, height = 0, left = 0, top = 0, zoom = 1, base = 0;
  let symbols = [], landmarks = [], frame;

  function project() {
    if (!loaded || !base) return;
    const scale = base * zoom;
    const w = image.naturalWidth * scale, h = image.naturalHeight * scale;
    left = w + 2 * margin < width ? (width - w) / 2 : clamp(left, width - w - margin, margin);
    top = h + 2 * margin < height ? (height - h) / 2 : clamp(top, height - h - margin, margin);
    surface.style.transform = `translate(${left}px, ${top}px) scale(${scale})`;
    // Keep strokes in screen pixels: a scaled HTML ancestor would shrink
    // the SVG dashes to less than one pixel on an overview.
    if (!routeLayer.hidden) {
      routeLine.style.transform = `translate(${left}px, ${top}px)`;
      routeLine.style.width = `${w}px`;
      routeLine.style.height = `${h}px`;
    }

    // Reserve fixed points first, then fit labels around them. Never move a
    // marker away from its actual position just to make its name fit.
    const occupied = [];
    function reserve(x, y, halfWidth, halfHeight) {
      if (x - halfWidth < 0 || y - halfHeight < 0 || x + halfWidth > width || y + halfHeight > height) return false;
      if (occupied.some(b => Math.abs(x - b.x) < halfWidth + b.w && Math.abs(y - b.y) < halfHeight + b.h)) return false;
      occupied.push({x, y, w: halfWidth, h: halfHeight});
      return true;
    }
    for (const point of symbols) {
      const x = point.x = left + w * point.px / 100;
      const anchor = top + h * point.py / 100;
      const y = point.y = anchor + (point.paired ? (anchor < 40 ? 27 : -27) : 0);
      if (point.paired) point.node.classList.toggle('below', anchor < 40);
      point.node.style.transform = `translate(${x}px, ${y}px)`;
      point.hidden = point.node.parentNode.hidden || x < -12 || anchor < -12 || x > width + 12 || anchor > height + 12;
      if (point.paired) point.node.hidden = point.hidden;
      if (!point.hidden) occupied.push({x, y, w: 13, h: 13});
    }
    for (const p of symbols) {
      if (p.hidden) continue;
      const flip = p.x > width / 2;
      const space = p.size / 2;
      const fits = reserve(p.x + (flip ? -1 : 1) * (space + 16), p.y, space + 2, 11);
      p.node.classList.toggle('flip', flip);
      p.node.classList.toggle('compact', !fits);
    }
    for (const p of landmarks) {
      const x = left + w * p.px / 100, y = top + h * p.py / 100;
      const show = p.key === selectedLandmark || (zoom >= p.min && reserve(x, y, p.size / 2 + 5, 11));
      p.node.hidden = !show;
      if (show) p.node.style.transform = `translate(${x}px, ${y}px) translate(-50%, -50%)`;
    }
    $('zoom-in').disabled = zoom === maxZoom;
    $('zoom-out').disabled = zoom === 1;
    $('map-telemetry').textContent = `×${zoom.toFixed(1)}`;
  }

  function schedule() {
    if (!frame) frame = requestAnimationFrame(() => { frame = 0; project(); });
  }

  function fit(reset = false) {
    if (!loaded || !view.clientWidth || !view.clientHeight || !image.naturalWidth) return;
    const cx = reset || !base ? 0.5 : (width / 2 - left) / (image.naturalWidth * base * zoom);
    const cy = reset || !base ? 0.5 : (height / 2 - top) / (image.naturalHeight * base * zoom);
    width = view.clientWidth;
    height = view.clientHeight;
    base = Math.min((width - 2 * margin) / image.naturalWidth, (height - 2 * margin) / image.naturalHeight);
    if (reset) zoom = 1;
    center(cx * 100, cy * 100);
  }

  function center(px, py) {
    left = width / 2 - px * image.naturalWidth * base * zoom / 100;
    top = height / 2 - py * image.naturalHeight * base * zoom / 100;
    project();
  }

  function scaleAt(factor, x = width / 2, y = height / 2) {
    const next = clamp(zoom * factor, 1, maxZoom);
    left = x - (x - left) * next / zoom;
    top = y - (y - top) * next / zoom;
    zoom = next;
    schedule();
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
  $('reset-map').onclick = () => { changeFloor(''); fit(true); };
  $('placing').onclick = () => setPlacing(!placing);
  $('pins-open').onclick = list;
  $('expand-map').onclick = () => expand(!root.classList.contains('expanded'));
  function toggleLayer(id, layer, visible = layer.hidden) {
    $(id).setAttribute('aria-pressed', String(visible));
    layer.hidden = !visible;
    if (layer === extractLayer && !routeLayer.hidden && loaded) renderSymbols();
    else schedule();
  }
  $('toggle-extracts').onclick = () => toggleLayer('toggle-extracts', extractLayer);
  $('toggle-gps').onclick = () => toggleLayer('toggle-gps', gpsLayer);
  $('toggle-route').onclick = () => showRoute(routeLayer.hidden);
  document.addEventListener('keydown', e => {
    if (e.key !== 'Escape' || $('modal').open || $('quick-search').open) return;
    if (placing) setPlacing(false);
    else if (focusedStop) focusRoute();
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
    schedule();
  };
  view.addEventListener('wheel', e => {
    if (!loaded || e.ctrlKey) return;
    e.preventDefault();
    const r = view.getBoundingClientRect();
    scaleAt(Math.exp(-clamp(e.deltaY * (e.deltaMode ? 30 : 1), -160, 160) / 400), e.clientX - r.left, e.clientY - r.top);
  }, {passive: false});
  view.oncontextmenu = e => {
    e.preventDefault();
    if (e.target.closest('button')) return;
    const r = view.getBoundingClientRect();
    mark(e.clientX - r.left, e.clientY - r.top);
  };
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
      schedule();
    }
    p.x = x; p.y = y;
  };
  view.onpointerup = e => {
    const p = pointers.get(e.pointerId);
    pointers.delete(e.pointerId);
    if (p && !dragged && placing) mark(p.x, p.y);
  };
  view.onlostpointercapture = e => pointers.delete(e.pointerId);

  function changeFloor(name, key, autoFrame = false) {
    activeFloor = floor.value = name;
    selectedLandmark = key;
    const n = name ? location.floors.indexOf(name) + 1 : location.id === 'interchange' ? 2 : 0;
    const bounds = data.layers[n - 1];
    const src = bounds ? `/maps/floors/${location.id}-${n}.webp` : '';
    if (src && src === overlay.getAttribute('src')) {
      surface.classList.toggle('cutaway', Boolean(activeFloor));
    } else {
      surface.classList.remove('cutaway');
      overlay.hidden = true;
      if (src) overlay.src = src;
      else overlay.removeAttribute('src');
    }
    const labels = [];
    landmarks = [];
    data.points.forEach((point, i) => {
      const [text, px, py, level] = point;
      if (level && level !== (n || 2) && point !== key) return;
      const node = document.createElement('span');
      node.textContent = text;
      node.className = point === key ? 'located' : i < 7 ? 'major' : '';
      labels.push(node);
      landmarks.push({node, px, py, key: point, min: i < 7 ? 1 : i < 16 ? 1.35 : 2});
    });
    $('landmarks').replaceChildren(...labels);
    for (const p of landmarks) p.size = p.node.offsetWidth;
    renderSymbols();
    if (autoFrame && bounds && base) {
      const [x0, y0, x1, y1] = bounds;
      zoom = clamp(78 / Math.max(x1 - x0, y1 - y0), 1, 7);
      center((x0 + x1) / 2, (y0 + y1) / 2);
    } else if (autoFrame) fit(true);
  }
  floor.onchange = () => changeFloor(floor.value, null, true);
  overlay.onload = () => {
    overlay.hidden = false;
    surface.classList.toggle('cutaway', Boolean(activeFloor));
  };
  overlay.onerror = () => {
    if (!overlay.hasAttribute('src')) return;
    notify('Этаж не загрузился. Показываем основной уровень.');
    changeFloor(location.floors[data.layers.indexOf(null)]);
  };
  image.onerror = () => {
    if (!location?.image) return;
    view.hidden = $('tools').hidden = true;
    message.hidden = false;
    message.replaceChildren('Не удалось загрузить схему. Откройте внешнюю карту или обновите страницу.');
  };
  image.onload = () => {
    loaded = true;
    view.hidden = $('tools').hidden = false;
    message.hidden = true;
    changeFloor('');
    fit(true);
  };
  new ResizeObserver(() => fit(!base)).observe(view);

  function marker(layer, px, py, cls, glyph, label, title, action, paired = false) {
    const node = document.createElement('button');
    node.type = 'button';
    node.title = title;
    node.className = cls;
    node.setAttribute('aria-label', title);
    const tag = document.createElement('span');
    tag.textContent = label;
    node.append(glyph, tag);
    node.onclick = action;
    layer.append(node);
    symbols.push({node, px, py, tag, size: 0, paired});
    return node;
  }
  function showRoute(on) {
    if (on && !route.some(s => s.hasPos)) {
      notify('У целей нет координат. Смотри список маршрута.');
      return;
    }
    if (routeLayer.hidden === !on) return;
    if (!on) focusedStop = null;
    toggleLayer('toggle-route', routeLayer, on);
    if (loaded) renderSymbols();
  }

  function currentStop(stop) {
    return stop && route.find(s => s.hasPos && (stop.id ? s.id === stop.id :
      s.x === stop.x && s.y === stop.y && s.kind === stop.kind && s.floor === stop.floor && s.title === stop.title));
  }

  function focusRoute(stop) {
    if (!stop) {
      focusedStop = null;
      renderSymbols();
      return;
    }
    if (!loaded || !base) return notify('Карта пока недоступна.');
    const current = currentStop(stop);
    if (!current) return notify('Точки нет на текущей карте.');
    setPlacing(false);
    focusedStop = current;
    if (routeLayer.hidden) toggleLayer('toggle-route', routeLayer, true);
    const level = location.floors?.includes(current.floor) ? current.floor : '';
    if (activeFloor !== level || selectedLandmark) changeFloor(level);
    else renderSymbols();
    focusPoint(current.x, current.y, 3.5);
  }

  function renderRoute(visible) {
    const hasPoints = route.some(s => s.hasPos);
    $('toggle-route').hidden = !hasPoints;
    if (!hasPoints && !routeLayer.hidden) {
      focusedStop = null;
      toggleLayer('toggle-route', routeLayer, false);
    }
    if (routeLayer.hidden && !routeLayer.childElementCount) return;
    routeLayer.replaceChildren();
    if (routeLayer.hidden) {
      order.removeAttribute('d');
      visited.removeAttribute('d');
      return;
    }
    routeLayer.append(routeCaption);
    focusedStop = currentStop(focusedStop);
    if (focusedStop && !visible(focusedStop)) focusedStop = null;
    const groups = new Map();
    let line = '', done = '', previous = '';
    route.forEach((s, i) => {
      if (!s.hasPos) return;
      if (!visible(s)) {
        previous = '';
        return;
      }
      const key = `${s.x},${s.y}`;
      if (!groups.has(key)) groups.set(key, []);
      groups.get(key).push(i);
      if (s.kind === 'backup') return;
      if (previous && previous !== key) {
        const leg = `M${previous}L${key}`;
        if (s.visited) done += leg;
        else line += leg;
      }
      previous = key;
    });
    order.setAttribute('d', line);
    visited.setAttribute('d', done);
    for (const indices of groups.values()) {
      // Several objectives may share one door. Keep one true anchor and
      // cycle through their numbers instead of scattering them on the map.
      const selected = indices.findIndex(i => route[i] === focusedStop);
      const n = selected >= 0 ? indices[selected] : indices.find(i => !route[i].visited) ?? indices[0];
      const s = route[n];
      const pin = pins.some(p => visible(p) && p.x === s.x && p.y === s.y);
      const paired = pin || (!extractLayer.hidden && exits.some(e => e.hasPos && e.x === s.x && e.y === s.y));
      const label = s.floor && !activeFloor ? `${s.title} · ${pin ? '' : '≈ '}${s.floor}` : s.title;
      const title = indices.map(i => `${i + 1}. ${route[i].visited ? 'Пройдено · ' : ''}${route[i].title} · ${route[i].detail}`).join('\n');
      const glyph = String(n + 1) + (indices.length > 1 ? '+' : '');
      const b = marker(routeLayer, s.x, s.y, `marker route-marker route-${s.kind}`, glyph, label, title,
        () => focusRoute(route[selected < 0 ? n : indices[(selected + 1) % indices.length]]), paired);
      b.classList.toggle('paired', paired);
      b.classList.toggle('visited', Boolean(s.visited));
      b.classList.toggle('focused', selected >= 0);
    }
    routeCaption.replaceChildren(groups.size ? 'Порядок точек, не путь по местности' : 'На этом этаже нет точек маршрута');
    if (focusedStop) {
      const n = route.indexOf(focusedStop) + 1;
      const detail = document.createElement('span');
      detail.textContent = `${n}. ${focusedStop.visited ? 'Пройдено · ' : ''}${focusedStop.title} · ${focusedStop.detail}`;
      const close = document.createElement('button');
      close.type = 'button';
      close.textContent = '×';
      close.setAttribute('aria-label', 'Скрыть описание точки');
      close.onclick = () => focusRoute();
      routeCaption.append(detail, close);
    }
  }

  function renderSymbols() {
    markersLayer.replaceChildren();
    gpsLayer.replaceChildren();
    extractLayer.replaceChildren();
    symbols = [];
    const visible = p => !activeFloor || !p.floor || p.floor === activeFloor;
    $('pins-count').textContent = pins.length;
    $('find-place').hidden = !data.points.length && !exits.some(ex => ex.hasPos) && !pins.length && !positions.length;
    $('pins-open').hidden = !pins.length;
    pins.forEach((p, i) => {
      if (!visible(p)) return;
      const label = p.floor && !activeFloor ? `${p.label} · ${p.floor}` : p.label;
      marker(markersLayer, p.x, p.y, `marker kind-${p.kind || 'note'}`, String(i + 1), label, label, () => select(p));
    });
    $('gps-count').textContent = positions.length;
    $('toggle-gps').hidden = !positions.length;
    for (const pos of positions) {
      if (!visible(pos)) continue;
      const cone = document.createElement('i');
      cone.style.transform = `rotate(${pos.yaw}deg)`;
      const title = `${pos.name} · снимок PrtScn${pos.floor ? ' · ≈ ' + pos.floor : ''}`;
      const b = marker(gpsLayer, pos.mapX, pos.mapY, 'gps-marker' + (pos.playerId === meId ? ' me' : ''), cone, '', title, () => focusPoint(pos.mapX, pos.mapY));
      b.dataset.name = pos.name + (pos.floor && !activeFloor ? ` · ≈ ${pos.floor}` : '');
      b.dataset.time = pos.updatedAt;
    }
    refreshAges();
    exits.forEach((ex, i) => {
      if (!ex.hasPos) return;
      const cls = 'extract-pin ' + ex.verdict + (myExits.includes(ex.name) ? ' mine' : '');
      const b = marker(extractLayer, ex.x, ex.y, cls, String(i + 1), ex.name, `${ex.name} · ${ex.reason}`, () => selectExit(ex));
      b.dataset.exit = ex.name;
      b.classList.toggle('focused', ex.name === focusedExit);
      b.onmouseenter = () => hoverExit(ex.name);
      b.onmouseleave = () => hoverExit('');
    });
    $('toggle-extracts').hidden = !extractLayer.childElementCount;
    renderRoute(visible);
    // Measure once per content change, not during every frame of a drag.
    for (const p of symbols) p.size = p.tag.offsetWidth || 120;
    project();
  }
  function refreshAges() {
    for (const b of gpsLayer.children) {
      b.classList.toggle('stale', Date.now() / 1000 - b.dataset.time > 90);
      b.lastChild.textContent = `${b.dataset.name} · ${age(b.dataset.time)}`;
    }
  }
  setInterval(refreshAges, 15000);

  function highlightExit(name) {
    focusedExit = name;
    for (const node of extractLayer.children) node.classList.toggle('focused', node.dataset.exit === name);
  }
  function focusPoint(px, py, factor = 2.5) {
    if (!loaded || !base) return;
    zoom = Math.max(zoom, factor);
    center(px, py);
    view.focus({preventScroll: true});
    if (!root.classList.contains('expanded')) view.scrollIntoView({block: 'nearest'});
  }
  function focusExit(ex) {
    if (!loaded || !ex.hasPos || !exits.some(e => e.name === ex.name)) return notify('Выхода нет на текущей карте.');
    toggleLayer('toggle-extracts', extractLayer, true);
    highlightExit(ex.name);
    focusPoint(ex.x, ex.y);
  }
  function focusPin(p) {
    if (!loaded || !pins.some(pin => pin.id === p.id)) return notify('Метки уже нет на карте.');
    changeFloor(location.floors?.includes(p.floor) ? p.floor : '');
    focusPoint(p.x, p.y);
  }
  $('find-place').onclick = () => {
    const items = [];
    for (const p of positions) items.push({name: p.name, section: `Снимок · ${age(p.updatedAt)}`, go: () => {
      toggleLayer('toggle-gps', gpsLayer, true);
      changeFloor(location.floors?.includes(p.floor) ? p.floor : '');
      focusPoint(p.mapX, p.mapY);
    }});
    for (const p of pins) items.push({name: p.label, section: 'Метка', go: () => focusPin(p)});
    route.forEach((s, i) => {
      if (s.hasPos) items.push({name: s.title, section: `Маршрут · ${i + 1}`, go: () => focusRoute(s)});
    });
    for (const ex of exits) if (ex.hasPos) items.push({name: ex.name, section: 'Выход', go: () => focusExit(ex)});
    for (const point of data.points) {
      const [name, x, y, n] = point, level = n ? location.floors[n - 1] : '';
      items.push({name, section: level || 'Ориентир', go: () => { changeFloor(level, point); focusPoint(x, y, 3.5); }});
    }
    locate(items, location.id);
  };

  function update(map, nextPins, opts) {
    const changed = !location || location.id !== map.id || location.image !== map.image;
    location = map;
    pins = nextPins || [];
    exits = opts.exits;
    route = opts.route || [];
    myExits = opts.myExits;
    positions = opts.positions.filter(p => p.hasMapXY && p.map === map.id);
    meId = opts.meId;
    if (changed) {
      data = atlasData[map.id];
      activeFloor = focusedExit = '';
      focusedStop = null;
      toggleLayer('toggle-route', routeLayer, false);
      order.removeAttribute('d');
      visited.removeAttribute('d');
      setPlacing(false);
      expand(false);
      pointers.clear();
      loaded = false;
      base = 0;
      const link = external(map.url, map.name);
      $('map-link').hidden = !link;
      if (link) $('map-link').href = link.href;
      $('map-key').hidden = $('map-telemetry').hidden = !map.image;
      view.hidden = $('tools').hidden = true;
      message.hidden = false;
      image.alt = map.name;
      overlay.removeAttribute('src');
      overlay.hidden = true;
      surface.classList.remove('cutaway');
      if (map.image) {
        message.textContent = 'Загрузка карты…';
        floor.hidden = !data.layers.length;
        floor.replaceChildren(new Option('Обзор', ''), ...(map.floors || []).map(f => new Option(f, f)));
        image.src = map.image + '?v=22';
      } else image.removeAttribute('src');
    }
    if (!map.image) message.replaceChildren(fieldReport());
    else if (loaded) renderSymbols();
  }
  return {update, showRoute, focus: point => 'hasPos' in point ? focusRoute(point) : focusPin(point), focusExit, highlightExit};
}
