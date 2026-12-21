// Runs inside Google Messages for web. Reads the texts the page already shows and hands them to the logger on
// this PC. It never sends anything anywhere else, and it only reads: it does not type, send or delete.
(() => {
  'use strict';
  if (window.__mmTextLoggerLoaded) return;
  window.__mmTextLoggerLoaded = true;

  const CUTOFF = new Date(2026, 11, 13).getTime(); // logging began Dec 13
  const $ = (s, r = document) => r.querySelector(s);
  const $$ = (s, r = document) => Array.from(r.querySelectorAll(s));
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const norm = (s) => (s || '').replace(/\s+/g, ' ').trim().toLowerCase();
  const CHAT_PATH = /\/web\/conversations\/[^/]+$/;
  const log = (...a) => console.debug('[Miles Man text logger]', ...a);

  // ---- is the person using this tab? Only then do we hold off from opening other chats.
  let lastInput = Date.now();
  for (const ev of ['mousemove', 'mousedown', 'keydown', 'wheel', 'touchstart']) {
    addEventListener(ev, (e) => { if (e.isTrusted) lastInput = Date.now(); }, true);
  }
  const userIdle = () => document.hidden || Date.now() - lastInput > 45000;

  // ---- reading the open chat
  function parseWhen(label) {
    const m = /(?:Sent|Received) on ([A-Za-z]+ \d{1,2}, \d{4}) at (\d{1,2}:\d{2})\s*([AP]M)/i.exec(label || '');
    if (!m) return null;
    const t = Date.parse(m[1] + ' ' + m[2] + ' ' + m[3].toUpperCase());
    return Number.isNaN(t) ? null : t;
  }

  function headerTitle() {
    const el = $('mws-header .title-name') || $('mws-header h2');
    return el ? el.innerText.trim() : '';
  }

  function messageIds() {
    return $$('mws-message-wrapper [data-e2e-message-id]').map((e) => e.getAttribute('data-e2e-message-id'));
  }

  function readOpen() {
    if (!CHAT_PATH.test(location.pathname)) return null;
    const title = headerTitle();
    if (!title) return null;
    const conv = location.pathname.split('/').pop();
    const active = $$('mws-conversation-list-item a.list-item').find((a) => a.getAttribute('href') === location.pathname);
    const isGroup = !!(active && $('mws-group-avatar', active));
    const out = [];
    for (const w of $$('mws-message-wrapper')) {
      const core = $('[data-e2e-message-wrapper-core]', w);
      const id = core && core.getAttribute('data-e2e-message-id');
      if (!id) continue;
      const labelEl = $$('[aria-label]', w).find((e) => /(Sent|Received) on /.test(e.getAttribute('aria-label')));
      const label = labelEl ? labelEl.getAttribute('aria-label') : '';
      const when = parseWhen(label);
      if (!when || when < CUTOFF) continue;
      const afterTime = label.replace(/^[\s\S]*?(?:Sent|Received) on [^.]*?(?:AM|PM)/i, '');
      if (/sending|failed|not sent|couldn.t send/i.test(afterTime)) continue; // not delivered yet
      const outgoing = core.getAttribute('data-e2e-message-outgoing') === 'true';
      const text = $$('mws-text-message-part', w)
        .map((p) => (($('.part-content', p) || p).innerText || '').trim())
        .filter(Boolean)
        .join('\n');
      const hasMedia = $$('mws-message-part-router > *', w).some((e) => e.tagName.toLowerCase() !== 'mws-text-message-part');
      if (!text && !hasMedia) continue;
      out.push({
        id, conv, title, isGroup, text, hasMedia,
        dir: outgoing ? 'sent' : 'received',
        sender: outgoing ? 'Me' : (label.split(' said:')[0] || '').trim(),
        rcs: core.getAttribute('data-e2e-message-rcs') === 'true',
        ts: new Date(when).toISOString(),
      });
    }
    return out;
  }

  // ---- handing texts to the logger (through the extension's background script)
  const acked = new Set(); // ids the logger has taken, so each is sent once
  const send = (msg) => new Promise((res) => {
    try {
      chrome.runtime.sendMessage(msg, (r) => { void chrome.runtime.lastError; res(r || null); });
    } catch (e) { res(null); } // extension was updated or reloaded: this page needs a refresh
  });
  async function flush(msgs) {
    const fresh = msgs.filter((m) => !acked.has(m.id));
    for (let i = 0; i < fresh.length; i += 100) {
      const r = await send({ type: 'ingest', messages: fresh.slice(i, i + 100) });
      if (!r || !r.ok) return false; // logger not running: try again on the next pass
      (r.accepted || []).forEach((id) => acked.add(id));
    }
    return true;
  }

  // ---- watching the chat that is open
  let busy = false; // true while we are opening other chats ourselves
  async function scanOpen() {
    if (busy) return;
    const msgs = readOpen();
    if (msgs && msgs.length) await flush(msgs);
  }
  let scanTimer = null;
  new MutationObserver(() => { clearTimeout(scanTimer); scanTimer = setTimeout(scanOpen, 900); })
    .observe(document.body, { childList: true, subtree: true, characterData: true });

  // ---- watching the chat list for activity in chats that are not open
  let sigs = null; // chat href -> what the list showed when we last read it
  const failures = {};
  function readList() {
    return $$('mws-conversation-list-item a.list-item').map((a) => ({
      a,
      href: a.getAttribute('href'),
      name: ($('.conversation-name', a) || {}).innerText || '',
      sig: norm(($('.conversation-name', a) || {}).innerText) + '|' + norm(($('mws-conversation-snippet', a) || {}).innerText),
    })).filter((x) => x.href);
  }
  const saveSigs = () => { try { chrome.storage.local.set({ sigs }); } catch (e) { /* page needs a refresh */ } };

  function waitFor(cond, timeout) {
    return new Promise((resolve) => {
      let done = false;
      const finish = (v) => { if (!done) { done = true; obs.disconnect(); clearInterval(iv); clearTimeout(to); resolve(v); } };
      const check = () => { try { if (cond()) finish(true); } catch (e) { /* keep waiting */ } };
      const obs = new MutationObserver(check);
      obs.observe(document.body, { childList: true, subtree: true, attributes: true });
      const iv = setInterval(check, 250);
      const to = setTimeout(() => finish(false), timeout);
      check();
    });
  }

  // Opens a chat, reads it, and returns to the chat that was open. Opening a chat marks it read on the phone.
  async function deepRead(it) {
    busy = true;
    const back = location.pathname;
    const before = new Set(messageIds());
    try {
      it.a.click();
      const ok = await waitFor(() => {
        if (location.pathname !== it.href) return false;
        const ids = messageIds();
        return ids.length > 0 && !ids.some((id) => before.has(id)) && norm(headerTitle()) === norm(it.name);
      }, 12000);
      if (ok) {
        await sleep(1200); // let the last messages render
        const msgs = readOpen();
        if (msgs && msgs.length) await flush(msgs);
        const now = readList().find((x) => x.href === it.href);
        sigs[it.href] = (now || it).sig;
      } else if ((failures[it.href] = (failures[it.href] || 0) + 1) >= 3) {
        sigs[it.href] = it.sig; // give up on this one until it changes again
      }
      if (back !== it.href && CHAT_PATH.test(back)) {
        const prev = readList().find((x) => x.href === back);
        if (prev) prev.a.click();
      }
    } finally {
      busy = false;
    }
  }

  async function pollList() {
    if (busy || !sigs) return;
    const items = readList();
    if (!items.length) return;
    const pending = items.filter((it) => sigs[it.href] !== it.sig);
    if (!pending.length) return;
    for (const it of pending) {
      if (it.href === location.pathname) { // the open chat is handled by scanOpen
        await scanOpen();
        sigs[it.href] = it.sig;
      } else if (userIdle()) {
        await deepRead(it);
      } else {
        break; // someone is using this tab: wait until they stop
      }
    }
    saveSigs();
  }

  // ---- start
  chrome.storage.local.get('sigs', (v) => {
    sigs = (v && v.sigs) || {};
    log('started');
  });
  setInterval(pollList, 5000);
  setInterval(() => { scanOpen(); send({ type: 'ingest', messages: [] }); }, 30000); // also tells the logger we are alive
})();
