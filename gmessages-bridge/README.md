# Google Messages bridge

**Current setup: the Chrome extension** (below). Google now requires a browser security token (BotGuard) for the
Google-account pairing used by the Go `libgm` side, so a new pairing is no longer possible; the extension reads
Google's own Messages for web page instead and needs no pairing.

Logs every text you send **and** receive in Google Messages, including RCS chats, to a local file.
It pairs like "Messages for web" (messages.google.com) using the open-source `libgm` library from
[mautrix-gmessages](https://github.com/mautrix/gmessages) (AGPL). Nothing goes to the cloud: output goes to
`messages.jsonl` in this folder, which the CRM reads locally.

## Use

Build once (Go lives in `D:\go-tools\go`):

```powershell
$env:PATH = "D:\go-tools\go\bin;$env:PATH"; $env:GOPATH="D:\go-tools\gopath"; $env:GOCACHE="D:\go-tools\gocache"
go build -o gmessages-bridge.exe .
```

1. **Pair** (once): `.\gmessages-bridge.exe pair`, then on the phone open Google Messages > profile picture >
   *Device pairing* > *QR code scanner* and scan the code. It saves `session.json`.
2. **Run**: `.\gmessages-bridge.exe run` and leave it open. Each text is printed and appended to `messages.jsonl`.
3. **Optional backfill**: `.\gmessages-bridge.exe backfill 50` also logs the last 50 messages of each recent chat
   (marked `"backfill": true`). Already-logged messages are skipped via `seen-ids.txt`.

Each line of `messages.jsonl`:

```json
{"id":"...","conversationId":"...","direction":"sent|received","phones":["+1555..."],"names":["..."],
 "isGroup":false,"text":"...","hasMedia":false,"transport":"sms|mms|rcs|unknown","ts":"2026-12-12T17:00:00Z"}
```

## Chrome extension (Messages for web)

`extension/` is a small Chrome extension that reads the texts shown on `messages.google.com/web` and hands them to the
logger (`run`) over `127.0.0.1`. Nothing leaves this PC.

Install once, in the Chrome you use on the office PC:

1. Open `chrome://extensions`, turn on **Developer mode** (top right), click **Load unpacked**, and choose the
   `gmessages-bridge\extension` folder.
2. Open `https://messages.google.com/web` in Chrome and sign in / pair it with your phone the usual way (profile picture >
   *Device pairing*). Leave that tab open. The extension opens it in a pinned tab each time Chrome starts.
3. In Chrome's settings > Performance, add `messages.google.com` to the sites that stay active, so the tab is not put to sleep.

How it works: new messages in the open chat are logged as they appear. For chats that are not open, it watches the chat
list; when one shows new activity and the tab is not being used (45 s without input, or the tab is in the background),
it opens that chat, reads it, and returns to the previous chat. **Opening a chat marks it read on the phone.**
Messages older than Dec 13 are ignored, and only what the page has loaded (about the last 30 per chat) is read.
The first run reads every chat in the list once. Chrome may remind you at startup that a developer-mode extension is
on; keep it. `GET /v1/status` shows `"browserLogger": true` while the extension is checking in.

If Google changes Messages for web, the selectors in `extension/content.js` may need updating.

## Google-account pairing (phones with no QR scanner) — no longer possible

1. Open a **private window** in Firefox. This matters: cookies copied from a normal window get replaced by the
   browser and the bridge is signed out. Chrome can bind cookies to the device, which also breaks this.
2. Sign in at messages.google.com/web, press F12 > *Network*, reload, and filter for `config`.
3. Right-click the `/web/config` request > copy as cURL (POSIX/bash). Paste into `cookies.txt` in this folder.
4. Close the private window **without signing out**, then run `.\gmessages-bridge.exe pair-google` and tap
   the emoji it prints on your phone. `cookies.txt` is deleted as soon as it is read.
5. Run `.\gmessages-bridge.exe backfill 50` to catch up on anything missed, and leave it running.

## If it gets unlinked

`bridge.log` says `SIGNED OUT`, or the phone no longer lists it under paired devices:

1. `Stop-Process -Name gmessages-bridgew`
2. `.\gmessages-bridge.exe relink` and tap the emoji on the phone. This reuses the saved Google login; only if it
   says the login is no longer valid, do the full Google-account pairing above.
3. Start `gmessages-bridgew.exe run` again (or sign out of Windows and back in). Don't start it from an app's
   terminal: it is killed when that app closes or updates.

## In the CRM

`run` also serves client texts to the CRM on `127.0.0.1:47615` (loopback only, CRM origin only). Click **Sync Texts** in
the CRM once on this PC. `gmessages-bridgew.exe` is the same program without a console window:

```powershell
go build -ldflags -H=windowsgui -o gmessages-bridgew.exe .
```

It starts at login (`HKCU\...\CurrentVersion\Run`, value `MilesmanTextBridge`; turn it off under Task Manager >
Startup apps) and writes status, never message text, to `bridge.log`. Stop it before rebuilding:
`Stop-Process -Name gmessages-bridgew`. After an outage or sleep it re-checks the last 30 messages of each recent chat.

## Caveats

- **Unofficial.** Google can change the protocol and break it. If it logs a fatal error, re-run `pair`.
- The phone must stay online with Google Messages as the default SMS app. Unpairing the device on the phone stops it.
- `session.json` lets anyone read your texts. It is git-ignored; never share it.
- Media is only flagged (`hasMedia`), not downloaded. Reactions and edits are ignored.
- Logs only while this PC is on.
