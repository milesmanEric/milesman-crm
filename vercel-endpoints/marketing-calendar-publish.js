// Miles Man CRM — Marketing Calendar public share link: publish + AI-draft
// endpoint.
//
// WHY THIS EXISTS: marketing-calendar-view.html (in the main milesman-crm
// repo, served by GitHub Pages) is a public, no-login read-only page that
// shows the current Marketing Plan/Calendar to anyone with the link. It
// works by fetching a small static file, marketing-calendar-data.json,
// from that same repo. Writing to GitHub needs a token that can push
// commits — a real secret that must never live in index.html's own
// client-side JS (anyone could read it from page source and push
// arbitrary commits to the repo). This endpoint holds that token
// server-side instead: the CRM app POSTs the latest Marketing Calendar
// snapshot here (automatically, debounced, whenever it changes — see
// scheduleMarketingCalendarPublish()/publishMarketingCalendarSnapshot()
// in index.html), and this endpoint commits it to the repo on the app's
// behalf.
//
// Two unrelated jobs share this one file (routed by the `op` query param)
// purely to stay under Vercel Hobby's 12-Serverless-Function cap — same
// reason api/x.js/api/facebook.js/api/wordpress.js are each one file:
//   (no op param) — publish: CRM -> GitHub (above).
//   ?op=generate  — the public page's "Generate with AI" button. Since the
//     page is public with no login, this is gated by a separate access
//     code (MKT_CAL_AI_CODE) rather than the CRM's own publish secret, so
//     the two audiences (the CRM app vs. anyone with the share link) are
//     never checked against the same value. A validated request is
//     forwarded to api/claude-messages.js (same proxy the CRM's own
//     Marketing Plan "✨" button already uses — holds ANTHROPIC_API_KEY)
//     rather than re-implementing the Claude call here, so there's only
//     ever one place holding that key and one place that knows which
//     model it calls.
//
// WHERE THIS GOES: copy to api/marketing-calendar-publish.js in the
// milesman-auth Vercel project (same project as api/drive-token.js,
// api/mailchimp.js, etc.).
//
// NOTE ON THE 12-FUNCTION CAP: Vercel's Hobby (free) plan caps a
// deployment at 12 Serverless Functions — see the comment at the top of
// api/tiktok.js, which already had to merge two endpoints into one for
// this exact reason. If adding this file pushes the project over that
// cap, merge it into another low-traffic endpoint the same way (method
// or a query param tells the two apart) rather than removing something
// else outright.
//
// REQUIRED VERCEL ENV VARS (Project Settings -> Environment Variables):
//   MKT_CAL_PUBLISH_SECRET — any random string you pick. Must match the
//     MKT_CAL_PUBLISH_SECRET constant set in index.html. This is the only
//     thing standing between the publish half of this endpoint and
//     anyone on the internet overwriting the public Marketing Calendar
//     file — it does not need to be fancy, just not guessable and not
//     committed anywhere public other than this one env var.
//   GITHUB_TOKEN — a GitHub Personal Access Token (fine-grained, scoped
//     to ONLY the milesmanEric/milesman-crm repo, with just "Contents:
//     Read and write" permission — nothing broader) belonging to an
//     account that can push to that repo.
//   MKT_CAL_AI_CODE — a short code you give to whoever you want to be
//     able to use "Generate with AI" on the public share link. Anyone who
//     knows it can trigger a (paid) Claude API call, so keep it to people
//     you trust, and change it here any time without touching anything
//     else. If this is left unset, the generate button simply always
//     fails with server_not_configured rather than silently allowing
//     unrestricted use.
//
// No vercel.json rewrite needed for either half — callers hit this
// endpoint's own path directly (with or without ?op=generate).

const GITHUB_OWNER = 'milesmanEric';
const GITHUB_REPO = 'milesman-crm';
const GITHUB_BRANCH = 'main';
const DATA_FILE_PATH = 'marketing-calendar-data.json';
const CLAUDE_MESSAGES_URL = 'https://milesman-auth.vercel.app/api/claude-messages';

module.exports = async (req, res) => {
  res.setHeader('Access-Control-Allow-Origin', 'https://milesmaneric.github.io');
  res.setHeader('Access-Control-Allow-Methods', 'POST, OPTIONS');
  res.setHeader('Access-Control-Allow-Headers', 'Content-Type');

  if (req.method === 'OPTIONS') { res.status(200).end(); return; }
  if (req.method !== 'POST') { res.status(405).json({ error: 'method_not_allowed' }); return; }

  if (req.query && req.query.op === 'generate') {
    return handleGenerate(req, res);
  }
  if (req.query && req.query.op === 'airlines') {
    return handleAirlines(req, res);
  }
  return handlePublish(req, res);
};

// Airlines added in the CRM's trip form -> airlines-data.json, read by the
// public Book a Trip forms (airlines-extra.js).
async function handleAirlines(req, res) {
  const expectedSecret = process.env.MKT_CAL_PUBLISH_SECRET;
  const githubToken = process.env.GITHUB_TOKEN;
  if (!expectedSecret || !githubToken) {
    res.status(500).json({ error: 'server_not_configured' });
    return;
  }
  const body = req.body || {};
  if (body.secret !== expectedSecret) {
    res.status(401).json({ error: 'invalid_secret' });
    return;
  }
  if (!Array.isArray(body.airlines) || body.airlines.length > 100) {
    res.status(400).json({ error: 'invalid_airlines' });
    return;
  }
  const airlines = body.airlines.map((a) => {
    const logo = String((a && a.logo) || '');
    return {
      name: String((a && a.name) || '').replace(/[<>"`]/g, '').trim().slice(0, 60),
      logo: logo.length < 200000 && /^data:image\/png;base64,[A-Za-z0-9+/=]+$/.test(logo) ? logo : ''
    };
  }).filter((a) => a.name);

  const apiBase = `https://api.github.com/repos/${GITHUB_OWNER}/${GITHUB_REPO}/contents/airlines-data.json`;
  const ghHeaders = {
    Authorization: `Bearer ${githubToken}`,
    Accept: 'application/vnd.github+json',
    'Content-Type': 'application/json'
  };
  try {
    let sha;
    const getResp = await fetch(`${apiBase}?ref=${GITHUB_BRANCH}`, { headers: ghHeaders });
    if (getResp.ok) {
      sha = (await getResp.json()).sha;
    } else if (getResp.status !== 404) {
      res.status(502).json({ error: 'github_lookup_failed' });
      return;
    }
    const putResp = await fetch(apiBase, {
      method: 'PUT',
      headers: ghHeaders,
      body: JSON.stringify({
        message: 'Auto-publish added airlines',
        content: Buffer.from(JSON.stringify({ airlines }, null, 2)).toString('base64'),
        branch: GITHUB_BRANCH,
        ...(sha ? { sha } : {})
      })
    });
    if (!putResp.ok) {
      res.status(502).json({ error: 'github_write_failed' });
      return;
    }
    res.status(200).json({ success: true, count: airlines.length });
  } catch (e) {
    res.status(500).json({ error: 'proxy_error', error_description: e.message });
  }
}

async function handlePublish(req, res) {
  const expectedSecret = process.env.MKT_CAL_PUBLISH_SECRET;
  const githubToken = process.env.GITHUB_TOKEN;
  if (!expectedSecret || !githubToken) {
    res.status(500).json({ error: 'server_not_configured', error_description: 'MKT_CAL_PUBLISH_SECRET / GITHUB_TOKEN are not set on this Vercel project.' });
    return;
  }

  const body = req.body || {};
  if (body.secret !== expectedSecret) {
    res.status(401).json({ error: 'invalid_secret' });
    return;
  }
  if (!Array.isArray(body.items)) {
    res.status(400).json({ error: 'missing_items', error_description: 'items must be an array.' });
    return;
  }

  // Keep the published file to exactly the fields the public view page
  // needs — this is the one place that decides what's safe to make
  // public, independent of whatever shape index.html happens to send.
  const sanitized = body.items.map((it) => ({
    title: String(it && it.title || ''),
    channel: String(it && it.channel || ''),
    targetGroup: String(it && it.targetGroup || ''),
    date: String(it && it.date || ''),
    status: String(it && it.status || ''),
    notes: String(it && it.notes || '')
  }));

  const apiBase = `https://api.github.com/repos/${GITHUB_OWNER}/${GITHUB_REPO}/contents/${DATA_FILE_PATH}`;
  const ghHeaders = {
    Authorization: `Bearer ${githubToken}`,
    Accept: 'application/vnd.github+json',
    'Content-Type': 'application/json'
  };

  try {
    // Look up the file's current sha (required by GitHub's API to update
    // an existing file — omitted entirely the first time the file doesn't
    // exist yet, which creates it instead).
    let sha;
    const getResp = await fetch(`${apiBase}?ref=${GITHUB_BRANCH}`, { headers: ghHeaders });
    if (getResp.ok) {
      const getData = await getResp.json();
      sha = getData.sha;
    } else if (getResp.status !== 404) {
      const errText = await getResp.text();
      res.status(502).json({ error: 'github_lookup_failed', error_description: `GitHub returned ${getResp.status}: ${errText.slice(0, 300)}` });
      return;
    }

    const content = Buffer.from(JSON.stringify({ generatedAt: new Date().toISOString(), items: sanitized }, null, 2)).toString('base64');
    const putResp = await fetch(apiBase, {
      method: 'PUT',
      headers: ghHeaders,
      body: JSON.stringify({
        message: 'Auto-publish Marketing Calendar snapshot',
        content,
        branch: GITHUB_BRANCH,
        ...(sha ? { sha } : {})
      })
    });
    const putData = await putResp.json();
    if (!putResp.ok) {
      res.status(502).json({ error: 'github_write_failed', error_description: `GitHub returned ${putResp.status}: ${JSON.stringify(putData).slice(0, 300)}` });
      return;
    }
    res.status(200).json({ success: true, commitSha: putData.commit && putData.commit.sha });
  } catch (e) {
    res.status(500).json({ error: 'proxy_error', error_description: e.message });
  }
}

async function handleGenerate(req, res) {
  const expectedCode = process.env.MKT_CAL_AI_CODE;
  if (!expectedCode) {
    res.status(500).json({ error: 'server_not_configured', error_description: 'MKT_CAL_AI_CODE is not set on this Vercel project.' });
    return;
  }

  const body = req.body || {};
  if (body.code !== expectedCode) {
    res.status(401).json({ error: 'invalid_code' });
    return;
  }

  const item = body.item || {};
  const title = String(item.title || '').slice(0, 300);
  const channel = String(item.channel || '').slice(0, 100);
  const targetGroup = String(item.targetGroup || '').slice(0, 100);
  const notes = String(item.notes || '').slice(0, 2000);
  if (!title) {
    res.status(400).json({ error: 'missing_title', error_description: 'item.title is required.' });
    return;
  }

  const userPrompt = 'Title: ' + title + '\nChannel: ' + (channel || '(unspecified)') +
    '\nTarget group: ' + (targetGroup || 'General/All Clients') +
    '\nExisting notes: ' + (notes || '(none)');

  try {
    const claudeResp = await fetch(CLAUDE_MESSAGES_URL, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        system: 'You are a marketing copywriter for a small travel/cruise agency (Miles Man Travel). Given one item from the agency\'s marketing calendar, write ready-to-use marketing copy appropriate to its channel ("' + (channel || 'General') + '"), aimed at the target group "' + (targetGroup || 'General/All Clients') + '". Be specific and ready-to-use, not generic filler — reference cruises/travel where it fits naturally. Plain text only, no markdown formatting.',
        messages: [{ role: 'user', content: userPrompt }]
      })
    });
    const claudeData = await claudeResp.json();
    if (!claudeResp.ok || claudeData.error) {
      const desc = (claudeData && (claudeData.error && claudeData.error.message || claudeData.error_description)) || `Claude proxy returned ${claudeResp.status}`;
      res.status(502).json({ error: 'generate_failed', error_description: String(desc).slice(0, 300) });
      return;
    }
    const block = (claudeData.content || []).find((b) => b.type === 'text');
    const text = block ? block.text : '';
    if (!text) {
      res.status(502).json({ error: 'generate_failed', error_description: 'No draft text returned.' });
      return;
    }
    res.status(200).json({ success: true, text });
  } catch (e) {
    res.status(500).json({ error: 'proxy_error', error_description: e.message });
  }
}
