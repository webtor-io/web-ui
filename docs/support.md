# Support form and report confirmation

`handlers/support` serves the help center form (`/support`) and the link of
abuse-store's confirmation letter (`/support/confirm`). abuse-store decides
what a notice does; web-ui collects it, checks what the reporter left out, and
says what happened.

## Causes

The form value is the `PushRequest.Cause` it is sent as; links
(`/support?cause=2&infohash=…` on a torrent page, an async navigation of main) and old forms post the same
numbers, so they never change. The select lists them in `CauseTypes` order.

| Value | Cause | Needs (checked server-side, `reporterErr` / `needsInfohash`) |
|---|---|---|
| 0 | Copyright infringement (`ILLEGAL_CONTENT`) | a hash in the infohash field, the reporter's name or company, an email, both statements (good faith; accurate and authorized, under penalty of perjury) |
| 5 | Intimate image of me without consent (`INTIMATE_IMAGE`) | a hash, an email; the name is optional |
| 4 | Child sexual abuse material (`CSAM_REPORT`) | a hash; the email is optional, no statements |
| 1 | Malware | a hash |
| 2 | Site error | a hash |
| 3 | Question | nothing |

The browser marks the same fields `required` (`app/support.js`, from
`data-select` / `data-required-select`); the server's check is the one that
counts. A missing field comes back to the form as its own message
(`error.support_name_required`, `error.support_email_required`,
`error.support_statements_required`). The statement checkboxes post `true`:
gin binds a bool with `strconv.ParseBool`, which refuses the browser's default
`on`.

Hash extraction, the 20-hash cap and the scan bounds are unchanged (comments
in `handler.go`). Every notice goes with `Source=FORM`. `reporter_name` goes
only with a copyright or an intimate image notice, and `good_faith` and
`authorized` only with a copyright one: the browser still posts fields the
chosen cause hides, and they must not reach another cause's letter.

## Complaints about links (url-import Э2)

A link to a media file has a 40-hex ID too (`links.Is`, prefix
`a71016d62482`), so the hash extraction above takes it like a torrent's. Two
branches differ from a torrent:

- **A link's ID** (bare, or in a page address `https://webtor.io/<ID>`):
  banned by its ID like a hash. The notice also carries the fingerprint of
  the link's file bound to its source host — `link.fph` of rest-api's
  `GET /resource/<ID>` (internal claims, 5 s), 32 bytes in
  `PushRequest.Fingerprint` — never the bare `fp`, which would take the same
  file down on every other site (§5.3). abuse-store keeps a fingerprint on
  the primary hash only, so the first link ID the notice names goes first
  (`linkFirst`), the rest keep their order. When rest-api fails, the field is
  not hex or not 32 bytes, the notice goes without the fingerprint and a
  warning with `resource_id` is logged: the ban by the ID is not held up.
  Nothing is asked for a notice without a link ID, for a cause other than
  copyright or intimate image (abuse-store drops a public CSAM report's
  fingerprint, and the other causes ban nothing), or before Turnstile.
- **A source address**: the infohash field, trimmed, is one `http(s)://`
  address without whitespace and without a 40-hex token (`sourceAddress`).
  It bans nothing: the complaint goes to support as a letter (W2-7).
  - Cause: `CSAM_REPORT` stays itself: the complaint names nothing to
    block, and abuse-store takes such a CSAM report and mails it to support
    as one without a ban; copyright and intimate image go as `QUESTION`
    (abuse-store refuses those causes when they name no hash); the others as
    they are.
  - No `Infohash`, `ExtraInfohashes` or `Fingerprint`. The address and its
    parts go into no field: it may carry a secret (§11). The description is
    `Source key: <sk>` (`sk` = `links.SourceKey(links.Normalize(address))`;
    no line when `Normalize` refuses the address, a signed one included),
    `Cause: <the cause chosen>`, and what the form collected for that cause:
    `Reporter:` for copyright and intimate image, `Good faith:` and
    `Authorized:` for copyright. These stay in the text because the pushed
    `QUESTION` carries none of them. The reporter's own text comes last,
    after a blank line and `Description (from the reporter):`, so a
    `Source key:` line typed into it never stands before the real one.
  - Hashes in the description are not banned in this branch: the letter
    keeps them in the text for support.
  - The success page says `support.linkAccepted` for copyright, intimate
    image and CSAM; a question, site error or malware report naming an
    address gets the usual text.

  An address with a 40-hex token in it (a torrent index page with the
  infohash, `https://cdn.example.org/<hash>/a.mkv`) is not a source address:
  it is banned by that hash, as before.

The field's `pattern` takes an `http(s)://` address besides a hash and a
magnet.

What support does with an address letter, in the moderation session:
`torrent-store link keys --sk <sk>` lists the IDs of the address's versions;
the ban, after review, goes through the NAS ban channel (abuse-store's admin
port) with `sk` as the primary key, which closes every version of the
address, past and future, and those IDs in `extra_infohashes`, at most 20 in
all (§5.3). web-ui pushes nothing by `sk` itself: `sk` as the primary key of
a form notice would close the address on one unchecked complaint.

## What abuse-store answers

- `confirmation_sent=true`: with `--form-confirm` on, a copyright or intimate
  image notice is held, nothing is blocked, and the reporter gets a letter
  with the link. The success page says the report takes effect only once
  confirmed from that letter, within 72 hours (`support.confirmationSent`).
- `AlreadyExists` (every hash already blocked): the usual success page.
- `ResourceExhausted` on a copyright or intimate image notice (too many
  notices wait for confirmation, per address or in all):
  `error.support_too_many_pending`. On any other cause it can only be the
  transport's size limit, and the form shows the generic error.
- Anything else: the form with the error, as before.

A CSAM report that names a hash bans it at once, unverified
(`KIND_CSAM_REPORT`, the purge waits for review), up to abuse-store's daily
cap (`CSAM_REPORT_DAILY_CAP`). Past the cap, with more than 20 hashes, or
naming none, it is mailed to support only. abuse-store drops a public CSAM
report's fingerprint. The verified ban goes through its admin port.

## `/support/confirm`

The letter's link is `/support/confirm?t=<token>`. Mail scanners fetch every
link in a message, so the GET only renders a page with a button and calls
nothing; the button POSTs `t` with the session's `_csrf` (the global session
middleware checks it). The POST calls `Confirm` and renders:

| Status | Message |
|---|---|
| `CONFIRMED` | `support.confirm.confirmed` |
| `ALREADY_CONFIRMED` | `support.confirm.alreadyConfirmed` |
| `EXPIRED` | `support.confirm.expired` |
| `UNKNOWN`, or a status this build does not know | `support.confirm.invalid` |
| gRPC error | `error.support_confirm_failed`, with the button kept: the token stays usable |

A token that is empty or longer than 64 characters (abuse-store's are 43)
is an invalid link, 400, on the GET and the POST, and reaches no `Confirm`.

The token confirms the report, so it is kept out of the logs and analytics:
the handler never logs it, `helpers.RedactURL` replaces `t=` on this page in
the access log, and the Umami tracker sends the page as its bare path
(`docs/analytics.md`).
