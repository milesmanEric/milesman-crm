# Google Messages bridge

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

## Google-account pairing (phones with no QR scanner)

1. Open a **private window** in Firefox. This matters: cookies copied from a normal window get replaced by the
   browser and the bridge is signed out. Chrome can bind cookies to the device, which also breaks this.
2. Sign in at messages.google.com/web, press F12 > *Network*, reload, and filter for `config`.
3. Right-click the `/web/config` request > copy as cURL (POSIX/bash). Paste into `cookies.txt` in this folder.
4. Close the private window **without signing out**, then run `.\gmessages-bridge.exe pair-google` and tap
   the emoji it prints on your phone. `cookies.txt` is deleted as soon as it is read.
5. Run `.\gmessages-bridge.exe backfill 50` to catch up on anything missed, and leave it running.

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
