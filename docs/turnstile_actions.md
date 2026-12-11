# Turnstile on job starts

Since 2026-09-09 an anonymous start of a job — `POST /download-file`,
`/download-dir`, `/preview-image`, `/stream-audio`, `/stream-video`, and
since 2026-10 `/file-info` (docs/file_info.md) — must
carry a Cloudflare Turnstile token in `cf-turnstile-response`. Signed-in users
are not asked. Without the action key pair (`TURNSTILE_ACTION_SITE_KEY` /
`TURNSTILE_ACTION_SECRET_KEY`) nothing is checked and no widget is rendered —
the capability gates the behaviour.

## Why

After the seeder stopped loading torrents for status requests (cold stats),
the only way left for a bot to make a seeder work is to start a job. A bot that
cannot run the invisible widget cannot start one. Real users see nothing;
Cloudflare may ask a click from a suspicious environment (VPN, proxy).

## Pieces

- `services/turnstile`: second key pair (`NewAction`), helper predicates
  `useActionTurnstile` / `actionTurnstileSiteKey`.
- `handlers/action.verifyAction`: verifier call for anonymous requests, the
  client address from `CF-Connecting-IP` (the ingress does not restore it).
  Failure answers the usual card, `error.turnstile_failed`, 400.
- `assets/src/js/lib/turnstileAction.js`: capture-phase interception of the
  six forms, token into a hidden input, re-submit. Two widgets: a *warm*
  one rendered at page load into the hidden `#turnstile-action`
  (layouts/main), so the silent path costs one `execute()`; and, when
  Cloudflare wants a click, a *live* one rendered fresh inside the form's
  job-log block — a widget does not survive being moved in the DOM (checked
  on stage 2026-09-10: after `appendChild` the iframe is gone and the
  checkbox is dead).
- The moment a button is pressed the script writes a step into the form's
  job-log block (`#log-<id>`) in the job log's own markup — "Checking that
  you are not a robot" (`action.turnstileCheck`) with the pulsing dot — so
  the wait reads as the first step of the job and not as a dead button. The
  server's reply replaces the block: the job's log on success, the card on
  refusal. The live widget appears under that step.
- When Cloudflare wants a click, the line becomes "Tick the box to continue"
  (`action.turnstileInteractive`) only once the **live** widget's own
  `before-interactive-callback` says its checkbox is coming -- not when the
  warm one asks and the live one is rendered: a fresh widget took 4-12 s to
  show its box, and the line asked to tick an empty panel all that time (demo
  audit, 2026-12). Until then it keeps "Checking…" with its spinner. At the
  same moment the pressed button stops spinning but stays inactive
  (`lib/actionBusy.js` `awaitHuman`, `data-await-human` on the form; a press
  is still swallowed), and with it every button busy from the same press: a
  card's "try again" marks the page's own Watch busy too, which spun on over
  the viewer's wait until 2026-12. Once the check ends they spin again until
  the job answers.
- Both widgets, and the support form's, speak the page's language:
  `language` is `<html lang>` in Turnstile's code (`lib/turnstileLang.js`) --
  two letters, `zh-cn` and `pt-br` for the site's Simplified Chinese and
  Brazilian Portuguese. Left at `auto` Turnstile followed the browser, and a
  Russian page asked for its click in English. A language not in that table
  stays `auto`: a code Turnstile does not know might fail the widget, and with
  it every anonymous start. The table was checked against Cloudflare's list of
  supported languages from memory, not against the live page.
- A form that lives INSIDE its own job-log block -- the "Try again" of the
  no-peers card, "Continue at slow speed" of the slow card -- gets no step:
  replacing the block would detach the form, and `requestSubmit()` on a form
  that is not connected does nothing (the HTML form submission algorithm:
  such a form "cannot navigate"). The slot goes after the form instead. Until
  2026-10-14 both buttons did nothing for anonymous visitors.
- Signed-in accounts: the server does not check them, and neither does the
  client — `layouts/main` renders `#turnstile-action` only when `.User` has
  no auth, and the submit handler also steps aside when `window._userId` is
  set (the nav partial sets it; async navigation re-renders the nav). Known
  gap: sign-out is an async view, so a visitor who signs out and starts a job
  without a page load has no widget and gets the card once; a reload fixes it.
- A second capture listener on `submit` shares these forms: the HEVC
  passthrough declaration (`lib/player/decode-declaration.js`,
  `installSubmitHook`, installed by the layout before this one). It rewrites
  the hidden `decode` field of a `/stream-video` form on every pass, so the
  order of the two listeners does not matter: the first pass is stopped here,
  and the pass that reaches `lib/async.js` has been through both. It never
  stops or delays a submit.
- Deadlines: the script missing → the form goes out at once without a token
  (fail closed: the server refuses, the card says to disable blockers or
  sign in); script loaded but silent → after 15 s the hidden widget is
  dropped and a visible one (`appearance: always`) is rendered in the step
  block, with 120 s to finish (`fallback-timeout`); checkbox wanted → 120 s
  from the warm widget's ask, and 120 s again from the moment the live box
  shows (`interactive-timeout`: the box was there, nobody clicked;
  `no-box-timeout`: the live widget never showed its box -- a widget that did
  not load, not a person who walked away). Until 2026-12 the ask
  left the silent 15 s running from the press: a live box still loading at
  15 s (they take 4-12 s) got a second widget rendered into its slot by the
  fallback -- likely the `live-render-failed` refusals "at exactly 15 s" of
  2026-10-24.
  The silent case used to be refused at 15 s, which turned away real people
  on slow phones (2026-10-23: refused twice, then passed the support form's
  visible widget).
- The widget is a separate Turnstile widget in **managed** mode rendered with
  `appearance: interaction-only`. Invisible mode was tried first and rejected:
  it never shows the checkbox, so an unsure visitor just fails. The support
  form keeps its own managed widget.
- `handlers/action.logRefusal`: every refusal is one warning `turnstile
  refused job start` with `codes` (siteverify's `error-codes`;
  `missing-input-response` when no token came), `country` (`CF-IPCountry`),
  `ua`, `referer`, `action`. Loki: `{app="web-ui"} |= "turnstile refused"`.
  Read the codes before drawing conclusions from the 400 count on these
  endpoints: a client that never ran the widget and a person whose token was
  used twice both get a 400.
- `handlers/action.logFallbackPass`: a start that passed with a token from the
  visible fallback is an info line `turnstile passed after silent fallback`
  (`reason=silent-fallback:<ms>`). These are the people the 15 s refusal used
  to turn away; compare with `fallback-timeout` refusals.

## Testing the unhappy paths

Cloudflare's test keys work on any domain; put them into the stage values
(`values/web-ui-alt.yaml.gotmpl`, `turnstile.actionSiteKey` /
`actionSecretKey`) and `sync.sh --force web-stage`:

| Scenario | Site key | Secret |
|---|---|---|
| always passes silently | `1x00000000000000000000AA` | `1x0000000000000000000000000000000AA` |
| forces the interactive checkbox | `3x00000000000000000000FF` | `1x0000000000000000000000000000000AA` |
| token always refused (the card) | `1x00000000000000000000AA` | `2x0000000000000000000000000000000AA` |

Restore the real pair afterwards.

## Not covered on purpose

- `PUT /stream-video/<type>` (track switch on a running job) — not a start.
- Embed pages start jobs through `jobs/embed.go`, not these endpoints.
- API and Stremio paths — key-authenticated already.
