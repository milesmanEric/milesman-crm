// Miles Man CRM — Marketing Calendar public share link: publish endpoint.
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
//     MKT_CAL_PUBLISH_SECRET constant set in index.html (currently
//     blank — fill in the same value in both places). This is the only
//     thing standing between this endpoint and anyone on the internet
//     overwriting the public Marketing Calendar file — it does not need
//     to be fancy, just not guessable and not committed anywhere public
//     other than this one env var.
//   GITHUB_TOKEN — a GitHub Personal Access Token (fine-grained, scoped
//     to ONLY the milesmanEric/milesman-crm repo, with just "Contents:
//     Read and write" permission — nothing broader) belonging to an
//     account that can push to that repo.
//
// No vercel.json rewrite needed — index.html calls this endpoint's own
// path directly (no legacy URL to preserve, unlike tiktok.js's two
// merged halves).

const GITHUB_OWNER = 'milesmanEric';
const GITHUB_REPO = 'milesman-crm';
const GITHUB_BRANCH = 'main';
const DATA_FILE_PATH = 'marketing-calendar-data.json';

module.exports = async (req, res) => {
  res.setHeader('Access-Control-Allow-Origin', 'https://milesmaneric.github.io');
  res.setHeader('Access-Control-Allow-Methods', 'POST, OPTIONS');
  res.setHeader('Access-Control-Allow-Headers', 'Content-Type');

  if (req.method === 'OPTIONS') { res.status(200).end(); return; }
  if (req.method !== 'POST') { res.status(405).json({ error: 'method_not_allowed' }); return; }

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
};
