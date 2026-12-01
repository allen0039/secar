# SeHuaTang fixture role inventory

All samples are offline, synthetic representations of DOM shapes observed in
the user-authorized isolated browser session. No live response body, account,
Cookie, form hash, session value, real resource hash, tracker, username, or
working resource URL is retained.

| Role | File | DOM evidence retained | Deliberate substitutions |
| --- | --- | --- | --- |
| `list` | `list.html` | `tbody[id^=normalthread_]`, `a.s.xst`, `.by cite a`, `.by em span[title]`, type link and `.pg .nxt` pagination | Synthetic thread IDs, authors, dates, titles and pagination target |
| `list-page-2` | `list-page2.html` | Same list selectors; repeated thread row and terminal pagination block without `.nxt` | Synthetic duplicate page proving cross-page thread dedupe and stop condition |
| `detail-magnet` | `detail-magnet.html` | `#postlist > div[id^=post_]`, `.plhin`, `#thread_subject`, `.authi a.xw1`, `authorposton` span title, `td.t_f`, `.blockcode > div[id^=code_] > ol > li` | Inert magnet, synthetic body/author/date |
| `detail-ed2k` | `detail-ed2k.html` | Same detail structure and block-code selector used by the ED2K sample | Inert ED2K name, size and hash |
| `detail-torrent` | `detail-torrent.html` | `dl.tattl > dd > p.attnm > a[id^=aid]` and inert attachment URL | Synthetic attachment ID and filename |
| `login-expired` | `login-expired.html` | Discuz login title, `#main_message`, `form[id^=loginform_]`, username and credential fields | All session fields are inert or `<REDACTED>` |
| `challenge` | `challenge.html` | Local synthetic Cloudflare-style marker only | No live challenge response retained |
| `attachment-torrent` | `attachments/EBWH-362-fixture.torrent` | Minimal valid bencode with an `info` dictionary | Inert name, content length, piece bytes and no tracker |

The manifest is the sole URL map used by fixture mode. Its base is
`https://sehuatang.invalid/`; fixture mode never performs network access.
