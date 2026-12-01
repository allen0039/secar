# agaghhh fixture provenance

Captured on 2026-11-17 (Asia/Shanghai) from the user's normal Chrome session
(`1080xin.com` / `x1080x.com`). Raw captures stayed in `/tmp`; only sanitized
fixtures are stored here.

| Role | Request path | HTTP | Content type | Captured from |
|---|---|---|---|---|
| `bt-list` | `/boards/7RHPO2w4jFUYiDhDsxz0wE` | 200 | `text/html; charset=utf-8` | BT綜合區 |
| `bt-detail` | `/resources/0SYWjxTDWgvFrT5MpPIRkQ?page=1&order=asc` | 200 | `text/html; charset=utf-8` | 有碼BT, public magnet in post body |
| `subtitle-list` | `/boards/0YB5HUwgTlLJnll5PR3Sxz` | 200 | `text/html; charset=utf-8` | 外挂字幕 |
| `subtitle-detail` | `/resources/6VmCexnTS8A8Bql2hnq1SM?page=1&order=asc` | 200 | `text/html; charset=utf-8` | 外挂字幕, ZIP attachment metadata visible |
| `login-expired` | `/profile` | 200 | `text/html; charset=utf-8` | 未登录会员中心, page contains `請先登入` |
| `challenge` | `/` | 403 | `text/html; charset=UTF-8` | Cloudflare challenge (`cf-mitigated: challenge`) |

## Sanitization

- Removed all `<script>`, `<style>`, `<svg>`, `<img>`, `<iframe>`, media,
  external styles, comments, `data-*`, `on*`, `style`, `src`, `srcset`, `action`,
  `method`, hidden inputs, and form values.
- Replaced every `x1080x.com` / `1080xin.com` / `1080xin.vip` / `x999x.me`
  reference with `agaghhh.invalid`.
- Replaced `/users/...` links and their text with `#` / `user`.
- Kept only parser-relevant structure: board cards, resource links, titles,
  dates, counters, post body text, magnet URI, attachment name/size/status,
  the `請先登入` marker, and pagination.
- The challenge fixture is the genuine Cloudflare block page, rewritten only
  for the host name. Its inline `cf_chl_opt` marker is retained so
  `fetch.DetectChallenge` keeps classifying it as a challenge; it is never
  executed by tests.

## 4K scope cancellation

On 2026-11-17 the user confirmed that 1080/agaghhh 4K support is
**CANCELLED / OUT OF SCOPE**. The 4K board is not part of B2-Lite and there is
no future recovery promise. `4k-list.html` is retained only as a historical,
non-active sample. It is not referenced by `manifest.json` and must not be
used to imply an active 4K adapter.

`4k-detail` was never collected. No ED2K URI was guessed, inferred, or
synthesized. Gate0 now requires only the six B2-Lite roles listed above.

## Historical missing-role note

`4k-detail` is intentionally absent. Every public 4K detail page checked
(23 resources from `/boards/4p9onvFrBhb4GoTJjvMEwm`) exposes no ED2K URI; the
4K download is a login/VIP-gated attachment such as `snos00484_4K.rar` (735 B,
`高級VIP 6點` or VIP entitlement). The same applies to `[115ED2K]` posts in
`綜合資源`: the ED2K URI sits inside a login-gated TXT attachment.

Collecting this role requires either an explicit user authorization to log in
and download the paid/VIP attachment, or the user supplying the real ED2K URI.
No ED2K URI or attachment was guessed or synthesized.

On 2026-11-17 the user logged in and authorized the download. That session had
`點數 0.00` and no VIP plan; all 19 non-announcement 4K resources still showed
`無下載資格`. The attachment requires `高級VIP` / `永久VIP` / `黃金VIP` (the
cheapest shown plan is `高級VIP ¥288 / 365 天`). No purchase or download was
attempted.

## Safety

- No credential, cookie, token, email address, avatar, or user identifier was
  written to this repository.
- No attachment, magnet, ED2K URI, or challenge was fetched or executed by the
  fixtures.
- No paywall, login, VIP entitlement, or Cloudflare challenge was bypassed.
