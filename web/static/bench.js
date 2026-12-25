(() => {
  'use strict';
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  document.documentElement.classList.add('js');
  let scale = 0;

  // ---- both pages: the size of the drawing
  const canvas = () => $('.canvas');
  const setScale = x => {
    const c = canvas(); if (!c) return;
    scale = Math.min(1.5, Math.max(.35, x)); c.style.zoom = scale;
  };
  const fit = () => { const c = canvas(), s = $('#stage'); if (c && s) setScale(Math.min(1, Math.max(.8, (s.clientWidth - 6) / +c.dataset.w))); };
  const reveal = () => { const b = $('.blk.sel'), s = $('#stage'); if (b && s) { s.scrollLeft = b.offsetLeft * scale - s.clientWidth / 2 + 90; s.scrollTop = b.offsetTop * scale - s.clientHeight / 2 + 40; } };
  document.addEventListener('click', e => {
    const b = e.target.closest('[data-zoom]'); if (!b) return;
    if (b.dataset.zoom === 'fit') { const c = canvas(), s = $('#stage'); setScale((s.clientWidth - 6) / +c.dataset.w); } else setScale(scale * (b.dataset.zoom === '+' ? 1.2 : 1 / 1.2));
  });
  const hot = (id, on) => $$('.wires path').forEach(p => { if (p.dataset.from === id || p.dataset.to === id) p.classList.toggle('hot', on); });
  for (const [ev, on] of [['mouseover', true], ['mouseout', false]]) document.addEventListener(ev, e => { const b = e.target.closest && e.target.closest('.blk'); if (b) hot(b.dataset.node, on); });
  fit(); reveal();

  // ---- a run or a list: fetch it again when it moves
  const typing = r => { const a = document.activeElement; return r && r.contains(a) && /INPUT|TEXTAREA|SELECT/.test(a.tagName) || $$('textarea,input:not([type=hidden])', r).some(x => x.value !== x.defaultValue); };
  if ($('#runw')) {
    let timer = 0, busy = false;
    const again = async () => {
      timer = 0;
      const old = $('#runw'); if (busy || typing(old)) { later(1500); return; }
      busy = true;
      try {
        const r = await fetch(location.href, { headers: { Accept: 'text/html' } });
        if (!r.ok) return;
        const next = new DOMParser().parseFromString(await r.text(), 'text/html').getElementById('runw');
        if (!next || typing(old)) return;
        const st = $('#stage'), x = st ? st.scrollLeft : 0, y = st ? st.scrollTop : 0, side = $('.inspect'), sy = side ? side.scrollTop : 0, open = $$('details', old).map(d => d.open);
        const focus = document.activeElement && old.contains(document.activeElement) ? document.activeElement.getAttribute('href') : null;
        old.replaceWith(next);
        $$('details', next).forEach((d, i) => { if (open[i]) d.open = true; });
        if (canvas()) setScale(scale || 1);
        if ($('#stage')) { $('#stage').scrollLeft = x; $('#stage').scrollTop = y; } if ($('.inspect')) $('.inspect').scrollTop = sy;
        if (focus) { const f = $$('a', next).find(a => a.getAttribute('href') === focus); if (f) f.focus({ preventScroll: true }); }
      } finally { busy = false; }
    };
    const later = ms => { if (!timer) timer = setTimeout(again, ms); };
    const mine = e => { const d = JSON.parse(e.data), w = $('#runw').dataset; if (String(d.id) === w.run || w.list && String(d.list) === w.list) later(400); };
    addEventListener('load', () => { if (window.live) window.live.addEventListener('run', mine); });
    setInterval(() => { if (['queued', 'running', 'waiting'].includes($('#runw').dataset.state)) later(0); }, 6000);
    return;
  }
  if (!$('#benchw')) return;

  // ---- the bench
  const w = () => $('#benchw'), agent = w().dataset.agent, write = w().dataset.write === 'true', url = `/app/agents/${agent}/`;
  let node = new URLSearchParams(location.search).get('n') || '';
  const closed = new Map();
  const swap = (html, focus) => {
    const next = new DOMParser().parseFromString(html, 'text/html').getElementById('benchw');
    if (!next) { location.reload(); return; }
    const st = $('#stage'), x = st.scrollLeft, y = st.scrollTop, pal = $('.pal').scrollTop, side = $('.side').scrollTop;
    $$('.pal details').forEach(d => closed.set(d.dataset.group, d.open));
    const a = document.activeElement, was = a && a.closest('.panelf') ? a.name : '', panel = $('.panelf') && $('.panelf').dataset.panel, start = a && a.selectionStart;
    w().replaceWith(next);
    $$('.pal details').forEach(d => { if (closed.has(d.dataset.group)) d.open = closed.get(d.dataset.group); });
    if (scale) setScale(scale); else fit();
    $('#stage').scrollLeft = x; $('#stage').scrollTop = y; $('.pal').scrollTop = pal;
    const p = $('.panelf'); node = p ? p.dataset.panel : '';
    if (p && p.dataset.panel === panel) $('.side').scrollTop = side;
    history.replaceState(null, '', url + 'bench' + (node ? '?n=' + node : ''));
    if (focus) { const b = $(`.blk[data-node="${focus}"] .hd`); if (b) b.focus({ preventScroll: true }); } else if (was && p && p.dataset.panel === panel) {
      const f = p.elements[was], t = f && (f.length && !f.options ? f[f.length - 1] : f);
      if (t && t.focus) { t.focus({ preventScroll: true }); try { t.setSelectionRange(start, start); } catch { /* a select has none */ } }
    }
  };
  const say = (t, bad) => { const p = $('#say'); p.textContent = t; p.className = bad ? 'oops' : 'note'; };
  let line = Promise.resolve();
  // changes go out one after another, each with the state that the one before has left behind
  const op = (data, focus) => line = line.then(async () => {
    const f = data instanceof FormData ? data : new FormData();
    if (!(data instanceof FormData)) for (const k in data) f.append(k, data[k]);
    f.set('rev', w().dataset.rev); f.set('via', 'js'); f.set('back', 'bench');
    try {
      const r = await fetch(url + 'op', { method: 'POST', body: new URLSearchParams(f) });
      if (r.ok || r.status === 409 || r.status === 422) swap(await r.text(), focus); else say('This did not work. Please load the page again.', true);
    } catch { say('The server cannot be reached. The change was not saved.', true); }
  });
  const show = (id, focus) => line = line.then(async () => {
    const r = await fetch(url + 'bench' + (id ? '?n=' + id : '')); if (r.ok) swap(await r.text(), focus);
  }).catch(() => say('The server cannot be reached.', true));

  const middle = () => { const s = $('#stage'), z = scale || 1; let x = Math.round((s.scrollLeft + s.clientWidth / 2) / z) - 100, y = Math.round((s.scrollTop + s.clientHeight / 2) / z) - 60; while ($$('.blk').some(b => Math.abs(b.offsetLeft - x) < 30 && Math.abs(b.offsetTop - y) < 30)) { x += 30; y += 30; } return { x: Math.max(10, x), y: Math.max(10, y) }; };
  document.addEventListener('submit', e => {
    const f = e.target; if (!f.closest('#benchw') || e.defaultPrevented) return;
    e.preventDefault();
    const d = new FormData(f, e.submitter);
    if (f.matches('.addf')) { const m = middle(); d.set('x', m.x); d.set('y', m.y); }
    op(d);
  });
  document.addEventListener('change', e => { const f = e.target.closest('.side .panelf'); if (f && write) op(new FormData(f)); });
  document.addEventListener('click', e => {
    const g = e.target.closest('.golink'); if (g) { e.preventDefault(); show(new URL(g.href).searchParams.get('n')); return; }
    const h = e.target.closest('.blk .hd'); if (h && !e.ctrlKey && !e.metaKey) { e.preventDefault(); if (!moved) show(h.closest('.blk').dataset.node, h.closest('.blk').dataset.node); return; }
    if (node && !moved && e.target.closest('.stage') && !e.target.closest('.blk')) show('');
  });

  let moved = false;
  if (write) {
    let drag = null, link = null;
    const at = e => { const r = canvas().getBoundingClientRect(), z = scale || 1; return { x: (e.clientX - r.left) / z, y: (e.clientY - r.top) / z }; };
    document.addEventListener('pointerdown', e => {
      if (e.button) return;
      moved = false;
      const o = e.target.closest('.p.out'), h = e.target.closest('.blk .hd');
      if (o) {
        e.preventDefault();
        const b = o.closest('.blk'), x = b.offsetLeft + 200, y = b.offsetTop + o.offsetTop + 11, p = document.createElementNS('http://www.w3.org/2000/svg', 'path');
        p.setAttribute('class', 'new k-' + o.dataset.kind); $('.wires').append(p);
        link = { from: o.dataset.out, x, y, p }; canvas().classList.add('linking');
        $$('.p.in').forEach(i => i.classList.toggle('fits', i.closest('.blk') !== b && i.dataset.takes.split(' ').includes(o.dataset.kind)));
      } else if (h) { const b = h.closest('.blk'), m = at(e); drag = { b, dx: m.x - b.offsetLeft, dy: m.y - b.offsetTop, x: b.offsetLeft, y: b.offsetTop }; }
    });
    document.addEventListener('pointermove', e => {
      if (link) { const m = at(e); link.p.setAttribute('d', `M${link.x} ${link.y}C${link.x + 60} ${link.y} ${m.x - 60} ${m.y} ${m.x} ${m.y}`); }
      if (drag) {
        const m = at(e), x = Math.max(0, Math.round((m.x - drag.dx) / 10) * 10), y = Math.max(0, Math.round((m.y - drag.dy) / 10) * 10);
        if (!moved && Math.hypot(m.x - drag.dx - drag.x, m.y - drag.dy - drag.y) < 5) return;
        moved = true; drag.b.style.left = x + 'px'; drag.b.style.top = y + 'px'; drag.nx = x; drag.ny = y;
      }
    });
    const end = e => {
      if (link) {
        const l = link; link = null; moved = true; // the click that follows is no click on the empty bench
        l.p.remove(); canvas().classList.remove('linking');
        const t = e.type === 'pointerup' && document.elementFromPoint(e.clientX, e.clientY);
        let i = t && t.closest('.p.in');
        const b = t && t.closest('.blk');
        if (!i && b && b.dataset.node !== l.from.split('.')[0]) { const all = $$('.p.in', b); i = all.find(x => x.classList.contains('fits')) || all[0]; }
        if (i && i.closest('.blk').dataset.node !== l.from.split('.')[0]) op({ op: 'connect', from: l.from, node: i.closest('.blk').dataset.node, in: i.dataset.in });
      }
      if (drag) { const d = drag; drag = null; if (moved && d.nx !== undefined) op({ op: 'move', node: d.b.dataset.node, x: d.nx, y: d.ny }, d.b.dataset.node); }
    };
    document.addEventListener('pointerup', end); document.addEventListener('pointercancel', end);
    let hold = 0;
    document.addEventListener('keydown', e => {
      const h = document.activeElement && document.activeElement.closest && document.activeElement.closest('.blk'); if (!h || e.ctrlKey || e.metaKey || e.altKey) return;
      const d = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[e.key], id = h.dataset.node;
      if (d) {
        e.preventDefault(); const s = e.shiftKey ? 60 : 20, x = Math.max(0, h.offsetLeft + d[0] * s), y = Math.max(0, h.offsetTop + d[1] * s);
        h.style.left = x + 'px'; h.style.top = y + 'px'; clearTimeout(hold); hold = setTimeout(() => op({ op: 'move', node: id, x, y }, id), 450);
      } else if (e.key === 'Delete' || e.key === 'Backspace') { e.preventDefault(); op({ op: 'remove', node: id }); }
    });
  }
  addEventListener('load', () => {
    if (window.live) window.live.addEventListener('bench', e => {
      const d = JSON.parse(e.data);
      line.then(() => { if (String(d.id) !== agent || d.rev <= +w().dataset.rev) return; const p = $('.side .panelf'); if (p && p.contains(document.activeElement)) say('Somebody changed this agent. Your next change will show it.', true); else show(node).then(() => say('Somebody else changed this agent. You see the latest state.')); });
    });
  });
})();
