const $ = id => document.getElementById(id);
const clamp = (n, low, high) => Math.min(high, Math.max(low, n));
const maxZoom = 16;

// Only the terrain scales. Each marker keeps a fixed, touch-sized hit area.
export function createAtlas({place, select, list, external}) {
  const root = $('atlas'), view = $('viewport'), image = $('terrain');
  const pointers = new Map();
  let location, loaded = false, pins = [], placing = false, dragged = false;
  let width, height, left, top, zoom, base;

  function project() {
    const scale = base * zoom;
    const w = image.naturalWidth * scale, h = image.naturalHeight * scale;
    left = w < width ? (width - w) / 2 : clamp(left, width - w, 0);
    top = h < height ? (height - h) / 2 : clamp(top, height - h, 0);
    image.style.transform = `translate(${left}px, ${top}px) scale(${scale})`;
    const markers = $('markers').children;
    for (let i = 0; i < pins.length; i++) {
      const node = markers[i];
      const x = left + w * pins[i].x / 100, y = top + h * pins[i].y / 100;
      node.style.transform = `translate(${x}px, ${y}px)`;
      node.classList.toggle('flip', x > width / 2);
    }
    $('zoom-in').disabled = zoom === maxZoom;
    $('zoom-out').disabled = zoom === 1;
  }

  function fit(reset = false) {
    if (!loaded || !view.clientWidth || !view.clientHeight) return;
    const cx = reset ? .5 : (width / 2 - left) / (image.naturalWidth * base * zoom);
    const cy = reset ? .5 : (height / 2 - top) / (image.naturalHeight * base * zoom);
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
    if (on) view.focus({preventScroll:true});
  }

  function mark(x, y) {
    const px = 100 * (x - left) / (base * zoom * image.naturalWidth);
    const py = 100 * (y - top) / (base * zoom * image.naturalHeight);
    if (px < 0 || px > 100 || py < 0 || py > 100) return;
    setPlacing(false);
    place(px, py);
  }

  function expand(on) {
    root.classList.toggle('expanded', on);
    document.body.classList.toggle('map-open', on);
    $('expand-icon').setAttribute('href', on ? '#cross' : '#expand');
    $('expand-map').title = on ? 'Свернуть карту' : 'Развернуть карту';
    if (on) view.focus({preventScroll:true});
  }

  $('zoom-in').onclick = () => scaleAt(1.5);
  $('zoom-out').onclick = () => scaleAt(1 / 1.5);
  $('reset-map').onclick = () => fit(true);
  $('placing').onclick = () => setPlacing(!placing);
  $('pins-open').onclick = list;
  $('expand-map').onclick = () => expand(!root.classList.contains('expanded'));
  document.addEventListener('keydown', e => {
    if (e.key !== 'Escape' || $('modal').open) return;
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
  }, {passive:false});

  view.onpointerdown = e => {
    if (!loaded || e.button !== 0 || e.target.closest('button')) return;
    const r = view.getBoundingClientRect();
    const x = e.clientX - r.left, y = e.clientY - r.top;
    dragged = pointers.size > 0;
    pointers.set(e.pointerId, {x, y, startX:x, startY:y});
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
    if (location.image) unavailable('Не удалось загрузить карту. Метки недоступны.');
  };
  image.onload = () => {
    loaded = true;
    message.hidden = true;
    view.hidden = $('tools').hidden = false;
    fit(true);
  };
  new ResizeObserver(() => fit(!base)).observe(view);

  function update(map, nextPins) {
    if (location !== map) {
      location = map;
      $('map-key').hidden = !map.image || map.id === 'labs' || map.id === 'terminal';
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
      message.textContent = 'Загрузка карты…';
      image.alt = map.name;
      if (map.image) image.src = map.image;
      else {
        image.removeAttribute('src');
        unavailable('Для этой локации доступна только внешняя карта.');
      }
    }
    if (pins.length === nextPins.length && pins.every((pin, i) => pin.id === nextPins[i].id)) return;
    pins = nextPins;
    $('pins-count').textContent = pins.length;
    $('pins-open').disabled = !pins.length;
    $('markers').replaceChildren(...pins.map((pin, i) => {
      const marker = document.createElement('button');
      const name = document.createElement('span');
      name.textContent = pin.label;
      marker.className = 'marker';
      marker.append(String(i + 1), name);
      marker.title = pin.label;
      marker.onclick = () => select(pin);
      return marker;
    }));
    if (loaded && base) project();
  }

  function focus(pin) {
    zoom = Math.max(2, zoom);
    left = width / 2 - pin.x * image.naturalWidth * base * zoom / 100;
    top = height / 2 - pin.y * image.naturalHeight * base * zoom / 100;
    project();
    view.focus();
    view.scrollIntoView({block:'center'});
  }
  return {update, focus};
}
