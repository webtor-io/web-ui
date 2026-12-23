# Guest library

A visitor without an account saves torrents to a library and keeps their watch
positions. Both live in Redis under the session id and move into the account on
sign-in. Code: `services/guestlib` (the store), `handlers/library` (add, remove,
the page), `handlers/watch_history` (positions), `services/web/guest_library.go`
(the write predicate, the merge, the nav's count), `models/guest_merge.go`.

## Gate

| | needs |
|---|---|
| read: list, count, open, positions, remove, merge | the Redis session store (`REDIS_MASTER_SERVICE_HOST`) |
| write: save a torrent, save a position | the above, `GUEST_LIBRARY` and Postgres; per request, a session id and not the next-steps control group |

`guestlib.New` says which at start: `guest library: on`, or
`guest library is off` with `missing` (`GUEST_LIBRARY`,
`redis session store (REDIS_MASTER_SERVICE_HOST)`, `no database`); when the
store exists and only writes are closed, the line also has `reads=on`.

The list on `/lib` and the merge also need Postgres.

The gate is about configuration, not reachability: Redis is not pinged at start,
and a failure later is never "the guest library is off". `GET` and
`PUT /watch/position` and `/lib` answer 500, a failed save or removal redirects
with the error, and only the access checks and the counts take it as a logged
"no".

**Reads never ask the flag or the arm; only writes do.** With writes closed, a
visitor with nothing saved sees the site without a guest library: a sign-in link
on the button, `/lib` redirects to sign-in, `PUT /watch/position` answers 204,
`POST /lib/add` answers 403. What was saved earlier, before the flag was turned
off, still opens, shows on `/lib`, gives its positions, can be removed and
merges on sign-in until the keys expire. A saved position stays where it was
when writes closed, and is offered again on every return to the file.

The one write predicate of the handlers is `web.GuestLibraryWrites`; the
resource page's button repeats it in the template (`guestLibraryOn` and `.Arm`).

**The next-steps control group** (`docs/analytics.md`) writes as with writes
off, has no banner on `/lib`, and keeps the earlier `/login` texts for
`from=library` and `from=vault`. It reads, removes and merges like the
treatment. The sign-in texts and the Vault return link (below) depend on the arm
only, not on `GUEST_LIBRARY`.

## Keys and limits

| key | type | limit |
|---|---|---|
| `guestlib:lib:<sid>` | sorted set of resource ids, scored by the time saved | 50; the oldest is evicted, a repeated save keeps its time |
| `guestlib:pos:<sid>` | hash, resource id and path → position | 200; the least recently updated are evicted |

The hash field is the resource id, a NUL and the path; its value holds the
position, the duration, the watched mark and the time, so neither id nor path
is stored twice.

A resource id is `^[0-9a-f]{40}$`, a path is 1..1024 bytes.

Both keys live 30 days, renewed by every save and by `/lib`. The keys are named
by the session id, and a session lasts 30 days from its last save, so the same
saves and `/lib` also re-save the session, at most once a day
(`session.KeepAlive`): without that the library would go with the cookie however
often the guest came back.

A new session lives 3 days until its page asks to keep it (`GET /session/keep`):
sessions of clients that never return do not crowd the guest library out.

They are in the same Redis as the sessions, outside the session itself, which is
bounded to 4 KB. A Redis that evicts keys under memory pressure can drop a guest
library earlier, as it drops sessions.

## What a guest can do

| route or check | gate | a guest gets |
|---|---|---|
| `POST /lib/add` | write | saved; 403 closed, 400 not an id, 403 what they may not open |
| `POST /lib/remove` | read | removed; 403 without the store or a session id |
| `GET /lib/`, `GET /lib/:type` | read | the library page over their list; the sign-in with nothing saved and for `uploads`, `collections` |
| `PUT /watch/position` | write | saved; 204 and nothing saved when closed |
| `GET /watch/position` | read | the position or `{}`; 204 without the store or a session id |
| `ResourceLinks.MayOpen`, `MayFollowMagnet` | read | what they saved opens under `RESOURCE_LINKS_REQUIRE_SIGN_IN` and `MAGNET_LINKS_REQUIRE_SIGN_IN` |
| the resource page with `USE_DIRECT_LINKS` off (`hasAccessPermission`) | read | what they saved opens |
| `Resource.InLibrary` | read | the resource page shows "In library", with the removal |

A save writes the resource's `torrent_resource` row and no `library` row, which
belongs to a user. The `/lib` page takes names and sizes from that row, and the
merge skips an id that has none. A purge (a ban) deletes the row: `/lib` drops
such an id from the guest's library, so the nav and the sign-in line stop
counting it. Until the guest opens `/lib` they still do.

The resource page's button posts async and the nav is redrawn from the same
answer, so "Library N" comes with the save and is right after a removal.

A save asks `MayOpen` first: what is saved opens under the sign-in flags, so
saving without the check would be a way around them. A torrent saved while
`RESOURCE_LINKS_REQUIRE_SIGN_IN` was off stays open to that guest after it is
turned on, as long as the guest keys live. Bans, private torrents and someone
else's uploads are still refused by rest-api.

## Merge on sign-in

`web.GuestLibraryMiddleware` merges on a signed-in request, before the handler
runs. Only for an identity from the session, never from an access token
(`?token=`, API key, S3 key): the session cookie goes along with cross-site
requests, so another site could otherwise hand a visitor's library to its own
token's account.

The order is: read both keys, write them in one Postgres transaction, delete
exactly what was read. A closed tab, a dead pod or a lost reply leaves the keys,
and the next request repeats the merge, which changes nothing in the account.
What was saved between the read and the delete stays for the next request
(a newer position of a file that was read goes with it).

In the account:

- a library row it already has stays as it is, name and time;
- of two positions of a file the later one, by `updated_at`, wins;
- nothing is marked watched in `user_video_status`.

The middleware stands after authentication and the access token, whose
identities it tells apart, and after the routes of the sign-in pages: their
navbar reloads itself as soon as a sign-in lands (`app/nav.js`), ahead of the
return to the page, and a merge there would leave the page without the strip's
number. The auth handler gets the store for counts only, and sets the one of
`/login`'s navigation itself.

**The strip** ("N torrents from this browser are now in your account") is drawn
by the answer to the request that merged: a full page, or an async navigation to
`main`, which fills `#guest-library-merged` (`data-async-update-guestmerged`).
It is gone with the next one. It is lost, while the library still moves, when
that answer is a redirect, is for another block than main, or belongs to another
tab.

When these are the account's first torrents, the merge finishes the library step
of the checklist, so the strip comes with confetti (`data-step-done`,
`docs/onboarding.md`). The merge runs on any signed-in request and does not read
the checklist for this: `models.MergeGuest` says whether the library was empty,
and the control group, a hidden or a finished checklist are known already.

## A guest's `/lib`

The account's page (`docs/library.md`) over the guest's list: the Source and
Media tabs with counts, movies and series as posters, genres, sorting and
"Select" to remove several. Not there, as they are an account's: My files and
Collections (`/lib/uploads` and `/lib/collections` answer with the sign-in and
come back to the tab), "To collection" in select mode, the watched filter, the
watched and rating badges on cards, Vault marks and the note about Stremio.

One code path: `handlers/library` `index` runs the queries it runs for an
account, with `uuid.Nil` for the user and the saved ids as their last argument.
`models.guestLibrary` turns the ids into a `WITH library AS (…)`, which hides the
table of that name from the rest of the statement, so a section, a sort or a
filter cannot come to mean one thing for a guest and another for an account. A
new query of the page has to take the argument too; without it a guest gets
nothing in that place, never someone else's rows.

It is served `private, no-store` and `noindex`. The banner says the list is kept
in this browser and offers to sign in: in full on the first two visits to
`/lib/` in a session, tabs and sorting not counted, then one line
(`guest-library-shown` in the session). No banner where writes are
closed. With something saved, the navbar links to the page with the count.

With nothing saved the answer is the sign-in: the visitor may be an account's
owner who is signed out. Right after a removal on the page itself
(`?status=success`) it is the empty library instead, or a sign-in form would take
the place of the list. A removal in a browser with nothing saved reports no
success, so an account's owner who signed out in another tab gets the sign-in.

## Sign-in links

The banner links to `/login?from=library` and back to the page.
`/login?from=library` shows one line with the number of torrents signing in moves
(`guestLibrary.signInMoves`). `/login` is registered before the guest library
middleware, so the auth handler gets the store and reads the count itself,
without the flag or the arm.

Save to Vault, and the Vault link of the status hint, come back with
`?pledge-form=true`, so the pledge form is open after the sign-in; the control
group gets the link to the page alone.

## Events

`docs/analytics.md`, "Guest library".

## Data export

Merged rows are ordinary `library` and `watch_history` rows and go into the data
export (`docs/data_export.md`) as they are. The guest keys carry no user.
