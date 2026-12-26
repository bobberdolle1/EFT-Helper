export function openStash({show, el, row, stack, badge, button, text, small, fail, modal}) {
  const input = Object.assign(el('input'), {type: 'file', accept: 'image/png,image/jpeg', hidden: true});
  const choose = button('Выбрать снимок', null, () => input.click());
  const submit = button('Проверить', null, scan, 'primary');
  const cancel = button('Отменить', null, () => request?.abort());
  const status = small('PNG или JPEG до 8 МБ');
  status.setAttribute('role', 'status');
  const drop = el('div', 'stash-drop', input, row(choose, submit, cancel), status,
    small('Можно перетащить файл сюда или вставить через Ctrl+V.'));
  const results = stack();
  const root = stack(text('Вставь снимок схрона. Быстрее и точнее — несколько рядов с подписями в исходном размере.'), drop,
    small('По кнопке «Проверить» снимок уйдёт только на сервер штаба. Читаем локально, без сторонних сервисов. Снимок не сохраняем, списки не меняем.'), results);
  root.classList.add('stash');
  let file, request;
  const lifetime = new AbortController();
  const {signal} = lifetime;
  const active = () => modal.open && root.isConnected;

  function controls() {
    choose.disabled = !!request;
    submit.hidden = !file || !!request;
    cancel.hidden = !request;
    status.textContent = request ? 'Читаю подписи и сверяю со списками…' : file ?
      `${file.name || 'Снимок'} · ${Math.ceil(file.size / 1024)} КБ` : 'PNG или JPEG до 8 МБ';
  }
  function select(files) {
    if (request) return;
    modal.querySelector('#modal-error').hidden = true;
    results.replaceChildren();
    file = undefined;
    const img = files[0];
    if (files.length !== 1 || !['image/png', 'image/jpeg'].includes(img.type) || !img.size) {
      fail(new Error('Выбери один снимок в PNG или JPEG.'));
    } else if (img.size > 8 * 1024 * 1024) {
      fail(new Error('Снимок больше 8 МБ. Обрежь до сетки схрона.'));
    } else {
      file = img;
    }
    controls();
  }
  input.onchange = () => {
    if (input.files.length) select(input.files);
    input.value = '';
  };
  document.addEventListener('paste', e => {
    if (!active() || !e.clipboardData?.files.length) return;
    e.preventDefault();
    select(e.clipboardData.files);
  }, {signal});
  document.addEventListener('dragover', e => {
    if (!active() || !e.dataTransfer.types.includes('Files')) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = request ? 'none' : 'copy';
    drop.classList.toggle('over', !request);
  }, {signal});
  document.addEventListener('dragleave', e => {
    if (!e.relatedTarget) drop.classList.remove('over');
  }, {signal});
  document.addEventListener('drop', e => {
    if (!active() || !e.dataTransfer.files.length) return;
    e.preventDefault();
    drop.classList.remove('over');
    select(e.dataTransfer.files);
  }, {signal});
  modal.addEventListener('close', () => {
    lifetime.abort();
    request?.abort();
  }, {once: true});

  async function scan() {
    if (!file || request) return;
    modal.querySelector('#modal-error').hidden = true;
    request = new AbortController();
    const timer = setTimeout(() => request.abort('timeout'), 45000);
    controls();
    try {
      const response = await fetch('/api/stash', {
        method: 'POST', body: file, headers: {'Content-Type': file.type},
        redirect: 'error', cache: 'no-store', signal: request.signal,
      });
      if (response.status === 401) return location.reload();
      const data = await response.json().catch(() => null);
      if (!active() || request.signal.aborted) return;
      if (!response.ok || !Array.isArray(data?.items)) {
        fail(new Error(data?.error || 'Штаб не принял снимок. Попробуй меньший фрагмент.'));
        return;
      }
      render(data);
      file = undefined;
      choose.textContent = 'Другой снимок';
    } catch {
      if (active() && request.signal.reason === 'timeout') fail(new Error('Долго нет ответа. Попробуй меньший фрагмент.'));
      else if (active() && !request.signal.aborted) fail(new Error('Нет связи со штабом. Проверь подключение.'));
    } finally {
      clearTimeout(timer);
      request = undefined;
      controls();
    }
  }

  const direct = r => r.kind === 'list' || r.kind === 'quest';
  function reason(r) {
    const kind = {quest: 'Квест', later: 'На потом', hideout: 'Убежище'}[r.kind];
    return row(direct(r) && badge(r.player || 'Тебе', r.player ? 'untar' : 'good'),
      r.fir && badge('FIR', 'caution'), el('span', '', kind ? `${kind} · ${r.title}` : r.title),
      r.amount && el('strong', '', r.amount));
  }
  function card(item) {
    const now = item.reasons.filter(direct);
    const later = item.reasons.filter(r => !direct(r));
    const more = later.length && (now.length || later.length > 3);
    return el('article', 'stash-card',
      row(el('strong', '', item.title), item.label !== item.title && small(`«${item.label}»`)),
      ...now.map(reason), ...(more ? [el('details', '', el('summary', '', `На потом · ${later.length}`),
        stack(...later.map(reason)))] : later.map(reason)));
  }
  function render(data) {
    const now = [], team = [], later = [], other = [];
    for (const item of data.items) {
      if (item.reasons?.some(r => direct(r) && !r.player)) now.push(item);
      else if (item.reasons?.some(direct)) team.push(item);
      else if (item.reasons?.length) later.push(item);
      else other.push(item.title);
    }
    results.replaceChildren(row(badge(data.mode, 'brass'), small(`Распознано видов: ${data.items.length}`)));
    if (!data.items.length) results.append(text('Не разобрал подписи. Пришли крупнее пару рядов без меню и подсказок.'));
    else {
      results.append(small('Цифры — из списков и условий, не со снимка. Не складывай их: цели могут совпадать. FIR — «Найдено в рейде», проверь галочку в игре.'));
      if (!data.hideout) results.append(small('В справочнике нет данных по убежищу.'));
      else if (data.builders) results.append(small('Со «Строителями Рефа» сверяем только модуль схрона.'));
    }
    if (data.truncated) results.append(text('Показана только часть. Проверь снимок по частям.'));
    if (now.length) results.append(el('h3', '', `Не продавай · ${now.length}`), ...now.map(card));
    if (team.length) results.append(el('h3', '', `Нужно отряду · ${team.length}`),
      small('Перед передачей проверь ограничения. Для FIR ищите вместе в рейде.'), ...team.map(card));
    if (later.length) results.append(el('h3', '', `Может пригодиться · ${later.length}`), ...later.map(card));
    if (data.items.some(item => item.reasons?.some(r => !direct(r)))) results.append(small('На потом — твои незакрытые задания вне активных и требования модулей. Проверь, что ещё не сдал и не построил.'));
    if (data.review?.length) results.append(stack(row(badge('Сверь вручную', 'caution'), small('Подпись неясная или подходит нескольким вещам.')), text(data.review.join(' · '))));
    if (other.length) results.append(el('details', '', el('summary', '', `Без совпадений в списках и условиях · ${other.length}`), text(other.join(' · '))));
    results.append(small('Могу пропустить вещь или ошибиться. Отсутствие в списке не значит, что можно продавать.'));
  }
  controls();
  show('Проверка схрона', root, {__modalOpts: {wide: true}});
}
