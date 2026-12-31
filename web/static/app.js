(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  $$('[data-toggle]').forEach(b => b.onclick = () => document.getElementById(b.dataset.toggle).classList.toggle('open'));
  $$('[data-submit]').forEach(s => s.onchange = () => s.form.submit());
  $$('[data-print]').forEach(b => b.onclick = () => print());
  const sent = new WeakMap();
  document.addEventListener('submit', e => {
    const b = e.submitter, f = e.target; if (b && b.dataset.confirm && !confirm(b.dataset.confirm)) return e.preventDefault();
    if (e.defaultPrevented || f.getAttribute('method') !== 'post') return;
    const what = [b?.getAttribute('formaction') || f.getAttribute('action'), ...[...new FormData(f)].map(([k, v]) => k + '=' + (v.name ?? v)), b?.name, b?.value].join('\n');
    if (sent.get(f) === what) return e.preventDefault(); // a double click sends the same form only once
    setTimeout(() => { if (!e.defaultPrevented) { sent.set(f, what); setTimeout(() => sent.delete(f), 10000); } });
  });
  const links = $$('aside nav a').filter(a => location.pathname === a.pathname || (!['/app', '/admin'].includes(a.pathname) && location.pathname.startsWith(a.pathname + '/')));
  if (links.length) links.at(-1).classList.add('on');
  if (document.body.classList.contains('app')) {
    const es = new EventSource('/app/live'); window.live = es;
    addEventListener('pagehide', () => es.close()); addEventListener('pageshow', e => { if (e.persisted) location.reload(); });
    es.addEventListener('notification', e => {
      const d = JSON.parse(e.data), u = $('#unread'); u.hidden = false; u.textContent = +(u.textContent || 0) + 1;
      const t = document.createElement('a'); t.className = 'toast'; t.textContent = d.title; t.href = d.href || '/app/notifications'; document.body.append(t); setTimeout(() => t.remove(), 6000);
    });
  }
})();
// player, transcript, notes
(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  const clock = ms => { const t = Math.max(0, Math.floor(ms / 1000)), p = n => String(n).padStart(2, '0'); return t >= 3600 ? `${Math.floor(t / 3600)}:${p(Math.floor(t / 60) % 60)}:${p(t % 60)}` : `${Math.floor(t / 60)}:${p(t % 60)}`; };
  const send = async (url, data) => {
    let r; try { r = await fetch(url, { method: 'POST', body: new URLSearchParams(data), headers: { accept: 'application/json' } }); } catch { return { error: 'The server could not be reached.' }; }
    if (r.redirected) return { error: 'You are signed out. Sign in again in another tab.' };
    return r.json().catch(() => ({ error: 'The server gave no usable answer.' }));
  };
  window.fc = { $, $$, clock, send };
  $$('[data-pick]').forEach(i => i.onfocus = () => i.select());
  $$('[data-ahead]').forEach(i => { if (!i.value) i.value = new Date(Date.now() + i.dataset.ahead * 864e5).toISOString().slice(0, 10); });
  const hero = $('#herowave');
  if (hero) { let s = 7, out = ''; const rnd = () => (s = s * 16807 % 2147483647) / 2147483647; for (let i = 0, talk = 1; i < 184; i++) { if (rnd() < (talk ? .06 : .4)) talk = talk ? 0 : 1; const h = talk ? 14 + rnd() * 78 * (.4 + .6 * Math.abs(Math.sin(i / 7))) : 3, c = i === 58 ? '#ff5b45' : i < 58 ? '#fdfbf4' : '#6b717a'; out += `<rect x="${i * 6}" y="${55 - (i === 58 ? 110 : h) / 2}" width="${i === 58 ? 2 : 3.4}" height="${i === 58 ? 110 : h}" rx="1.5" fill="${c}"/>`; } hero.innerHTML = out; }
  const box = $('#data'); if (!box) return;
  const D = JSON.parse(box.textContent), sound = $('#sound'), wave = $('#wave');
  const lines = $$('#lines .line1').map(el => ({ el, p: $('p', el), a: +el.dataset.a, b: +el.dataset.b, hue: (el.className.match(/\bu(\d)/) || [])[1] }));
  if (window.live && window.live.addEventListener) {
    let wait; const again = () => { clearTimeout(wait); wait = setTimeout(() => location.reload(), 250); };
    window.live.addEventListener('recording', e => { if (D.running && JSON.parse(e.data).id === D.id) again(); });
    window.live.addEventListener('note', e => { if (JSON.parse(e.data).id === D.note) again(); });
  }
  let peaks = null, quiet = [];
  const length = () => D.ms || (sound && isFinite(sound.duration) ? sound.duration * 1000 : 0);
  const style = getComputedStyle(document.documentElement), hueOf = i => style.getPropertyValue('--h' + i).trim();

  if (sound && D.sound) {
    const draw = () => {
      const w = wave.clientWidth, h = wave.clientHeight, k = devicePixelRatio || 1; if (!w) return;
      wave.width = w * k; wave.height = h * k; const g = wave.getContext('2d'); g.scale(k, k);
      const total = length() || 1, at = sound.currentTime * 1000, mid = h / 2 + 3, n = Math.floor(w / 3); let li = 0, top = 1;
      if (peaks) for (const v of peaks) if (v > top) top = v;
      for (let i = 0; i < n; i++) {
        const from = i / n * total, to = (i + 1) / n * total; let v = 0;
        if (peaks) for (let j = Math.floor(from / 100); j <= Math.min(peaks.length - 1, Math.floor(to / 100)); j++) v = Math.max(v, peaks[j]);
        while (li < lines.length - 1 && lines[li].b < from) li++;
        const l = lines[li], c = l && l.hue !== undefined && l.a <= to && l.b >= from ? hueOf(l.hue) : '#8d939c';
        g.globalAlpha = from <= at ? 1 : .42; g.fillStyle = c; const bh = Math.max(2, v / top * (h - 16)); g.fillRect(i * 3, mid - bh / 2, 2, bh);
      }
      g.globalAlpha = 1; g.fillStyle = '#fdfbf4';
      for (const m of D.marks || []) { const x = m.at_ms / total * w; g.beginPath(); g.moveTo(x - 4, 0); g.lineTo(x + 4, 0); g.lineTo(x, 7); g.fill(); g.globalAlpha = .35; g.fillRect(x - .5, 6, 1, h - 6); g.globalAlpha = 1; }
      g.fillStyle = '#ff5b45'; g.fillRect(at / total * w - 1, 0, 2, h);
    };
    const silence = () => {
      quiet = []; if (!peaks || !peaks.length) return;
      const s = [...peaks].sort((a, b) => a - b), low = s[Math.floor(s.length * .1)], high = s[Math.floor(s.length * .95)], edge = low + (high - low) * .12;
      let from = -1; for (let i = 0; i <= peaks.length; i++) { if (i < peaks.length && peaks[i] <= edge) { if (from < 0) from = i; } else { if (from >= 0 && i - from >= 8) quiet.push([from * 100 + 200, i * 100 - 150]); from = -1; } }
    };
    const loadPeaks = async () => {
      if (D.peaks) { const r = await fetch(D.base + '/peaks'); if (r.ok) peaks = new Uint8Array(await r.arrayBuffer()); }
      else if (D.id && D.ms) {
        const all = [];
        for (let n = 0; n * 300000 < D.ms; n++) {
          const r = await fetch(`${D.base}/piece/${n}`); if (!r.ok) break;
          const b = await new OfflineAudioContext(1, 1, 8000).decodeAudioData(await r.arrayBuffer()), x = b.getChannelData(0);
          for (let i = 0; i < x.length; i += 800) { let v = 0; for (let j = i; j < i + 800 && j < x.length; j++) v = Math.max(v, Math.abs(x[j])); all.push(Math.min(255, Math.round(v * 255))); }
          peaks = Uint8Array.from(all); draw();
        }
        const want = Math.ceil(D.ms / 100); while (all.length < want && want - all.length < 60) all.push(0);
        peaks = Uint8Array.from(all.slice(0, want + 50));
        if (D.edit) fetch(D.base + '/peaks', { method: 'POST', body: peaks, headers: { 'content-type': 'application/octet-stream' } }).catch(() => {});
      }
      silence(); draw();
    };
    loadPeaks().catch(() => draw());
    // follow the words
    let now = null, words = [], shown = -1, moved = 0; const later = matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth';
    addEventListener('wheel', () => moved = Date.now(), { passive: true }); addEventListener('touchmove', () => moved = Date.now(), { passive: true });
    const leave = () => { if (now) { now.el.classList.remove('now'); if (!now.el.querySelector('.edit1')) now.p.textContent = now.p.textContent; } now = null; shown = -1; };
    const timesOf = l => { const ws = l.p.textContent.split(/\s+/).filter(Boolean); let t = null; try { t = JSON.parse(l.el.dataset.w || 'null'); } catch {} if (t && t.length === ws.length) return t; const n = ws.reduce((s, w) => s + w.length + 1, 0); let at = 0; return ws.map(w => { const a = l.a + (l.b - l.a) * at / n; at += w.length + 1; return [a, l.a + (l.b - l.a) * at / n]; }); };
    const follow = ms => {
      if (!lines.length || !D.timed) return;
      let lo = 0, hi = lines.length - 1, i = -1; while (lo <= hi) { const m = (lo + hi) >> 1; if (lines[m].a <= ms + 20) { i = m; lo = m + 1; } else hi = m - 1; }
      const l = i >= 0 ? lines[i] : null;
      if (l !== now) { leave(); now = l; if (l && !l.el.querySelector('.edit1')) { l.el.classList.add('now'); words = timesOf(l); const f = document.createDocumentFragment(); l.p.textContent.split(/\s+/).filter(Boolean).forEach((w, j) => { if (j) f.append(' '); const s = document.createElement('span'); s.textContent = w; f.append(s); }); l.p.replaceChildren(f); if (!sound.paused && Date.now() - moved > 4000) { const r = l.el.getBoundingClientRect(); if (r.top < 220 || r.bottom > innerHeight - 90) l.el.scrollIntoView({ block: 'center', behavior: later }); } } }
      if (!l || !l.p.firstElementChild) return;
      let j = -1; if (ms <= l.b + 150) for (let k = 0; k < words.length; k++) if (words[k][0] <= ms + 10) j = k;
      if (j !== shown) { const ss = l.p.querySelectorAll('span,mark'); if (ss[shown]) { const s = document.createElement('span'); s.textContent = ss[shown].textContent; ss[shown].replaceWith(s); } const x = l.p.querySelectorAll('span,mark')[j]; if (x) { const m = document.createElement('mark'); m.textContent = x.textContent; x.replaceWith(m); } shown = j; }
    };
    let last = 0;
    const tick = () => {
      const ms = sound.currentTime * 1000; $('#clock').textContent = clock(ms);
      if ($('#quiet').checked && !sound.paused) { const q = quiet.find(q => ms >= q[0] && ms < q[1] - 200); if (q) sound.currentTime = q[1] / 1000; }
      follow(ms); if (Date.now() - last > 60) { draw(); last = Date.now(); }
    };
    const loop = () => { tick(); if (!sound.paused) requestAnimationFrame(loop); };
    const icon = () => { const on = !sound.paused; $('#play').setAttribute('aria-label', on ? 'Pause' : 'Play'); $('#play path').setAttribute('d', on ? 'M6 4h4v16H6zM14 4h4v16h-4z' : 'M7 4l13 8-13 8z'); };
    sound.onplay = () => { icon(); loop(); }; sound.onpause = () => { icon(); draw(); }; sound.onseeked = () => { last = 0; tick(); };
    sound.onloadedmetadata = () => { if (!D.ms) $('#total').textContent = clock(length()); last = 0; tick(); };
    sound.onerror = () => { $('#clock').textContent = 'This browser cannot play the file.'; };
    const seek = (ms, play) => { sound.currentTime = Math.max(0, Math.min(length() - 20, ms)) / 1000; last = 0; tick(); if (play) sound.play().catch(() => {}); };
    window.fc.seek = seek; window.fc.sound = sound;
    $('#play').onclick = () => sound.paused ? sound.play().catch(() => {}) : sound.pause();
    $('#speed').onchange = e => { sound.playbackRate = +e.target.value; sound.preservesPitch = true; };
    $$('[data-nudge]').forEach(b => b.onclick = () => seek(sound.currentTime * 1000 + b.dataset.nudge * 1000));
    let hold = false; const at = e => seek((e.clientX - wave.getBoundingClientRect().left) / wave.clientWidth * length());
    wave.onpointerdown = e => { hold = true; wave.setPointerCapture(e.pointerId); at(e); }; wave.onpointermove = e => { if (hold) at(e); }; wave.onpointerup = wave.onpointercancel = () => hold = false;
    addEventListener('resize', draw);
    document.addEventListener('click', e => {
      const a = e.target.closest('[data-at],a.t'); if (a) { e.preventDefault(); seek(+(a.dataset.at || a.closest('.line1').dataset.a), true); return; }
      const p = e.target.closest('#lines .line1 p'); if (!p || !D.timed || !getSelection().isCollapsed) return;
      const l = lines.find(l => l.p === p), c = document.caretPositionFromPoint ? document.caretPositionFromPoint(e.clientX, e.clientY) : null, r = c ? null : document.caretRangeFromPoint && document.caretRangeFromPoint(e.clientX, e.clientY);
      const node = c ? c.offsetNode : r && r.startContainer, off = c ? c.offset : r && r.startOffset; if (!l || !node || !p.contains(node)) return;
      const x = document.createRange(); x.setStart(p, 0); x.setEnd(node, off); const before = x.toString(), i = Math.max(0, before.split(/\s+/).filter(Boolean).length - (/\s$/.test(before) || !before ? 0 : 1)), t = timesOf(l)[i]; if (t) seek(t[0], !sound.paused);
    });
    const mark = async () => {
      const ms = Math.round(sound.currentTime * 1000), label = prompt(`Mark at ${clock(ms)}. What is it?`, ''); if (label === null) return;
      const r = await send(D.base + '/marks', { at_ms: ms, label }); if (r.error) alert(r.error); else location.href = `${D.base}?t=${ms}`;
    };
    if ($('#mark')) $('#mark').onclick = mark;
    addEventListener('keydown', e => { if (/INPUT|TEXTAREA|SELECT|BUTTON|A/.test(document.activeElement.tagName) && document.activeElement !== document.body || e.ctrlKey || e.metaKey || e.altKey) return; if (e.key === ' ') { e.preventDefault(); $('#play').click(); } if (e.key === 'ArrowLeft') seek(sound.currentTime * 1000 - 5000); if (e.key === 'ArrowRight') seek(sound.currentTime * 1000 + 5000); if (e.key === 'm' && $('#mark')) mark(); });
    const t = new URLSearchParams(location.search).get('t'); if (t && +t >= 0) { const go = () => seek(+t); sound.readyState ? go() : sound.addEventListener('loadedmetadata', go, { once: true }); }
  }
  const goal = location.hash.match(/^#l\d+$/) && $(location.hash); if (goal) { goal.scrollIntoView({ block: 'center' }); goal.classList.add('flash1'); }

  const field = (tag, set) => Object.assign(document.createElement(tag), set), button = (text, cls, fn) => field('button', { type: 'button', textContent: text, className: 'btn small ' + cls, onclick: fn });
  // correct a line
  if (D.edit && $('#lines')) $('#lines').addEventListener('click', e => {
    const pen = e.target.closest('.pen'); if (!pen) return; const el = pen.closest('.line1'), l = lines.find(l => l.el === el); if ($('.edit1', el)) return;
    const was = l.p.textContent.trim(), text = field('textarea', { value: was, rows: Math.max(2, Math.ceil(was.length / 62)) }), who = field('input', { value: el.dataset.who, placeholder: 'Speaker', maxLength: 60 }), bad = field('p', { className: 'problem', hidden: true }), form = field('div', { className: 'edit1' }), url = `${D.base}/lines/${el.id.slice(1)}`;
    who.setAttribute('list', 'names'); who.setAttribute('aria-label', 'Speaker'); text.setAttribute('aria-label', 'Text');
    const go = async (extra) => { const r = await send(url, { was, ...extra }); if (r.error) { bad.textContent = r.error; bad.hidden = false; return; } history.replaceState(null, '', `${D.base}?t=${Math.round(window.fc.sound ? window.fc.sound.currentTime * 1000 : 0)}`); sessionStorage.top = scrollY; location.reload(); };
    const row = field('div', { className: 'row' }); row.append(button('Save', '', () => go({ do: 'save', text: text.value, speaker: who.value })), button('Split at cursor', 'ghost', () => text.value.trim() !== was ? (bad.textContent = 'Save the text first.', bad.hidden = false) : go({ do: 'split', at: [...text.value.slice(0, text.selectionStart)].length })), button('Join with line above', 'ghost', () => go({ do: 'join' })), button('Delete', 'bad', () => confirm('Delete this line?') && go({ do: 'delete' })), button('Cancel', 'ghost', () => { form.remove(); l.p.hidden = false; }));
    text.onkeydown = k => { if (k.key === 'Enter' && !k.shiftKey) { k.preventDefault(); row.firstChild.click(); } if (k.key === 'Escape') row.lastChild.click(); };
    form.append(who, text, row, bad); l.p.hidden = true; el.append(form); text.focus();
  });
  if (sessionStorage.top) { scrollTo(0, +sessionStorage.top); delete sessionStorage.top; }
  const along = $('#along');
  if (along) {
    let from = null; const area = along.text; along.speaker.value = sessionStorage.who || ''; if (sessionStorage.typing) { delete sessionStorage.typing; area.focus(); }
    area.oninput = () => { if (from === null && window.fc.sound) from = Math.round(window.fc.sound.currentTime * 1000); if (!area.value) from = null; };
    area.onkeydown = e => { if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); along.requestSubmit(); } };
    along.onsubmit = async e => {
      e.preventDefault(); const end = window.fc.sound ? Math.round(window.fc.sound.currentTime * 1000) : 0, r = await send(D.base + '/lines', { text: area.value, speaker: along.speaker.value, start_ms: from || 0, end_ms: end }), bad = $('.problem', along);
      if (r.error) { bad.textContent = r.error; bad.hidden = false; return; } sessionStorage.who = along.speaker.value; sessionStorage.typing = 1; sessionStorage.top = scrollY + 60; history.replaceState(null, '', `${D.base}?t=${end}`); location.reload();
    };
  }
  // change a note
  const doc = $('#doc');
  if (doc) doc.addEventListener('click', e => {
    const pen = e.target.closest('.pen'), add = e.target.closest('.add'); if (!pen && !add) return;
    const base = `/app/notes/${doc.dataset.note}/items`, li = pen ? pen.closest('li') : field('li', {}), p = pen && $('p', li), was = p ? p.textContent : ''; if ($('.edit1', li)) return;
    if (add) { const ul = add.previousElementSibling; if ($('.edit1', ul)) return; ul.append(li); li.dataset.section = ul.dataset.section; }
    const text = field('textarea', { value: was, rows: 2 }), bad = field('p', { className: 'problem', hidden: true }), form = field('div', { className: 'edit1' }), row = field('div', { className: 'row' }); text.setAttribute('aria-label', 'Text');
    const go = async d => { const r = await send(pen ? `${base}/${li.dataset.item}` : base, d); if (r.error) { bad.textContent = r.error; bad.hidden = false; return; } sessionStorage.top = scrollY; location.reload(); };
    const s = window.fc.sound, at = s && s.currentTime > 0 ? Math.round(s.currentTime * 1000) : null, link = field('input', { type: 'checkbox', checked: at !== null }), lab = field('label', { className: 'check' });
    if (add && at !== null) { lab.append(link, `Link to ${clock(at)}`); }
    row.append(button('Save', '', () => go(pen ? { was, text: text.value } : { section: li.dataset.section, text: text.value, ...(at !== null && link.checked ? { at_ms: at } : {}) })), button('Cancel', 'ghost', () => { form.remove(); if (p) p.hidden = false; else li.remove(); })); if (pen) row.append(button('Delete', 'bad', () => go({ do: 'delete' }))); if (add && at !== null) row.append(lab);
    text.onkeydown = k => { if (k.key === 'Enter' && !k.shiftKey) { k.preventDefault(); row.firstChild.click(); } }; form.append(text, row, bad); if (p) p.hidden = true; li.append(form); text.focus();
  });
})();
// uploads and the recorder
(() => {
  const about = document.getElementById('about'), { $, $$, clock, send } = window.fc || {}; const nap = ms => new Promise(r => setTimeout(r, ms));
  $$('[data-rescue]').forEach(b => b.onclick = async () => { b.disabled = true; const r = await send(`/app/uploads/${b.dataset.rescue}/finish`, {}); if (r.recording) location.href = '/app/recordings/' + r.recording; else { const p = $('#rescued'); p.textContent = r.error; p.hidden = false; b.disabled = false; } });
  if (!about) return; about.onsubmit = e => e.preventDefault();
  const details = () => Object.fromEntries(new FormData(about));
  // put sends one part and says how much the server has. A lost connection is tried again for as long as the page is open.
  const put = async (id, blob, at, say) => {
    for (let wait = 1000; ; wait = Math.min(15000, wait * 2)) {
      try {
        const r = await fetch('/app/uploads/' + id, { method: 'PUT', body: blob, headers: { 'x-offset': at, accept: 'application/json' } }); if (r.redirected) throw new Error('You are signed out. Sign in again, then choose the file once more.');
        const j = await r.json(); if (r.ok) return j.got; if (r.status === 409 && j.got > at) return j.got; if (r.status === 409) { await nap(700); continue; } if (r.status < 500) throw new Error(j.error);
      } catch (x) { if (!(x instanceof TypeError) && !(x instanceof SyntaxError)) throw x; }
      say('Waiting for the connection'); await nap(wait);
      try { const s = await (await fetch('/app/uploads/' + id)).json(); if (s.got !== undefined && s.got !== at) return s.got; } catch {}
    }
  };
  const files = $('#files'), drop = $('#drop');
  if (files) {
    let line = Promise.resolve();
    const upload = async (f, li) => {
      const say = t => { li.firstChild.textContent = `${f.name}: ${t}`; }, bar = $('i', li), key = `up:${f.name}:${f.size}:${f.lastModified}`; let id = localStorage[key], at = 0;
      if (!f.size) { say('the file is empty'); return; }
      if (id) { const s = await fetch('/app/uploads/' + id).then(r => r.ok ? r.json() : null).catch(() => null); if (s && s.state === 'open' && s.size === f.size) at = s.got; else id = null; }
      if (!id) { const d = details(), r = await send('/app/uploads', { ...d, name: f.name, size: f.size }); if (r.error) { say(r.error); return; } id = localStorage[key] = r.id; }
      try {
        while (at < f.size) { say(`${Math.floor(at / f.size * 100)} percent`); bar.style.width = at / f.size * 100 + '%'; at = await put(id, f.slice(at, at + 4194304), at, say); }
        bar.style.width = '100%'; say('checking the file'); const r = await send(`/app/uploads/${id}/finish`, {}); delete localStorage[key]; if (r.error) { say(r.error); return; }
        const a = document.createElement('a'); a.href = '/app/recordings/' + r.recording; a.textContent = f.name + ' is ready. Open it'; li.replaceChildren(a); li.dataset.done = r.recording;
      } catch (x) { say(x.message); }
    };
    const take = fs => { if (!about.reportValidity()) return; for (const f of fs) { const li = document.createElement('li'), p = document.createElement('p'), b = document.createElement('div'); p.textContent = f.name + ': waiting'; b.className = 'prog'; b.append(document.createElement('i')); li.append(p, b); $('#ups').append(li); line = line.then(() => upload(f, li)); } };
    files.onchange = () => { take([...files.files]); files.value = ''; };
    drop.ondragover = e => { e.preventDefault(); drop.classList.add('over'); }; drop.ondragleave = () => drop.classList.remove('over'); drop.ondrop = e => { e.preventDefault(); drop.classList.remove('over'); take([...e.dataTransfer.files]); };
    return;
  }
  const big = $('#rec'); if (!big) return;
  const state = $('#recstate'), say = t => state.textContent = t, level = $('#level'), title = document.title; let R, stream, id, queue = [], at = 0, sending, marks = [], began = 0, before = 0, ended, lock, heard = [];
  if (!navigator.mediaDevices || !window.MediaRecorder) { big.disabled = true; say(isSecureContext ? 'This browser cannot record. Upload a file instead.' : 'Browsers allow recording only over HTTPS or on localhost. Upload a file instead.'); return; }
  const passed = () => before + (began ? performance.now() - began : 0);
  const pump = () => sending ||= (async () => { while (queue.length) { const parts = queue; queue = []; let b = new Blob(parts); while (b.size) { const got = await put(id, b.slice(0, 4194304), at, () => say('No connection. The recording goes on and is sent later.')); b = b.slice(got - at); at = got; } if (R.state === 'recording') say('Everything up to now is stored on the server.'); } })().catch(x => { say(x.message); throw x; }).finally(() => { sending = null; });
  const paint = an => { const buf = new Uint8Array(an.fftSize), g = level.getContext('2d'); let n = 0; const step = () => {
    if (R.state === 'inactive') return; requestAnimationFrame(step); $('#reclock').textContent = $('#livetime').textContent = clock(passed()); if (++n % 4) return;
    an.getByteTimeDomainData(buf); let v = 0; for (const x of buf) v = Math.max(v, Math.abs(x - 128)); if (R.state === 'recording') heard.push(v / 128); const w = level.width = level.clientWidth, h = level.height = level.clientHeight, k = Math.floor(w / 5); g.fillStyle = '#ff5b45'; heard = heard.slice(-k); heard.forEach((v, i) => { const b = Math.max(3, Math.min(1, v * 1.6) * h); g.fillRect(w - (heard.length - i) * 5, (h - b) / 2, 3, b); }); }; step(); };
  const start = async () => {
    if (!about.reportValidity()) return; if (!$('#told').checked) { say('Tell everybody who can be heard first, then tick the box.'); $('#told').focus(); return; }
    big.disabled = true; say('Waiting for the microphone');
    try { stream = await navigator.mediaDevices.getUserMedia({ audio: true }); } catch { big.disabled = false; say('The microphone is not available. Allow it in the browser and try again.'); return; }
    const d = details(); if (!d.title) d.title = 'Recording of ' + new Date().toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });
    const r = await send('/app/uploads', { ...d, name: 'recording', size: 0 }); if (r.error) { stream.getTracks().forEach(t => t.stop()); big.disabled = false; say(r.error); return; } id = r.id; at = 0;
    const type = ['audio/webm;codecs=opus', 'audio/mp4', 'audio/ogg;codecs=opus'].find(t => MediaRecorder.isTypeSupported(t)); R = new MediaRecorder(stream, { ...(type ? { mimeType: type } : {}), audioBitsPerSecond: 48000 });
    ended = new Promise(f => R.onstop = f); R.ondataavailable = e => { if (e.data.size) { queue.push(e.data); pump().catch(() => {}); } }; R.start(3000); began = performance.now(); before = 0;
    const cx = new AudioContext(), an = cx.createAnalyser(); cx.createMediaStreamSource(stream).connect(an); paint(an); stream.getAudioTracks()[0].onended = stop;
    big.disabled = false; big.classList.add('on'); big.setAttribute('aria-label', 'Stop recording'); $('#pause').disabled = $('#recmark').disabled = false; $('#live').hidden = false; document.body.classList.add('onair'); document.title = '● Recording'; say('Recording'); addEventListener('beforeunload', guard);
    try { lock = await navigator.wakeLock.request('screen'); } catch {}
  };
  const guard = e => { e.preventDefault(); };
  const stop = async () => {
    if (!R || R.state === 'inactive') return; big.disabled = true; before = passed(); began = 0; R.stop(); await ended; stream.getTracks().forEach(t => t.stop()); if (lock) lock.release().catch(() => {});
    $('#live').hidden = $('#sign').hidden = true; document.body.classList.remove('onair'); document.title = title; $('#pause').disabled = $('#recmark').disabled = true; big.classList.remove('on'); say('Sending the rest');
    try { while (queue.length || sending) { if (sending) await sending; else await pump(); } } catch { removeEventListener('beforeunload', guard); return; }
    const r = await send(`/app/uploads/${id}/finish`, { marks: JSON.stringify(marks) }); removeEventListener('beforeunload', guard); if (r.recording) location.href = '/app/recordings/' + r.recording; else say(r.error);
  };
  big.onclick = () => R && R.state !== 'inactive' ? stop() : start();
  $('#pause').onclick = e => { if (R.state === 'recording') { R.pause(); before = passed(); began = 0; e.target.textContent = 'Continue'; $('#live span').firstChild.textContent = 'Paused '; } else { R.resume(); began = performance.now(); e.target.textContent = 'Pause'; $('#live span').firstChild.textContent = 'Recording '; } };
  const mark = () => { const m = { at_ms: Math.round(passed()), label: '' }, li = document.createElement('li'), i = document.createElement('input'), s = document.createElement('span'); s.textContent = clock(m.at_ms); s.className = 'at'; i.placeholder = 'What is it? You can also leave this empty'; i.maxLength = 200; i.oninput = () => m.label = i.value; li.className = 'row'; i.style.flex = 1; li.append(s, i); marks.push(m); $('#recmarks').prepend(li); i.focus(); };
  $('#recmark').onclick = mark; addEventListener('keydown', e => { if (e.key === 'm' && !/INPUT|TEXTAREA|SELECT/.test(document.activeElement.tagName) && !$('#recmark').disabled) { e.preventDefault(); mark(); } });
  $('#showsign').onclick = () => { $('#sign').hidden = false; }; $('#sign').onclick = () => { $('#sign').hidden = true; };
})();
