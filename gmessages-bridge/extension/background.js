// Passes texts from the Messages tab to the logger on this PC (127.0.0.1 only), and keeps a Messages tab open.
const BRIDGE = 'http://127.0.0.1:47615';
const PAGE = 'https://messages.google.com/web/conversations';

chrome.runtime.onMessage.addListener((msg, sender, respond) => {
  if (sender.id !== chrome.runtime.id || !msg || msg.type !== 'ingest') return;
  (async () => {
    try {
      const r = await fetch(BRIDGE + '/v1/ingest', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ messages: msg.messages || [] }),
      });
      const j = await r.json();
      respond({ ok: r.ok, accepted: j.accepted || [] });
    } catch (e) {
      respond({ ok: false, error: String(e) });
    }
  })();
  return true; // answer asynchronously
});

// When Chrome starts (or the extension is first installed), open Messages in a pinned background tab if it isn't open.
async function ensureTab() {
  const tabs = await chrome.tabs.query({ url: 'https://messages.google.com/web/*' });
  if (!tabs.length) await chrome.tabs.create({ url: PAGE, pinned: true, active: false });
}
chrome.runtime.onStartup.addListener(ensureTab);
chrome.runtime.onInstalled.addListener(ensureTab);
