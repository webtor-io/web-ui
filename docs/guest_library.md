# What visitors saved before signing in

Visitors without an account used to be able to save torrents and watch positions
in their browser. They no longer can: "Add to library" is the sign-in for them,
and no position is kept. What was saved earlier still moves into the account
when they sign in.

Nothing writes these keys any more. The last of them expire 30 days after the
release that stopped writing. Then this page goes, together with
`services/guestlib`, `web.GuestLibraryMiddleware` (`services/web/guest_library.go`)
and `models.MergeGuest` (`models/guest_merge.go`).

## Keys

In the Redis of the sessions, by the session id:

| key | type |
|---|---|
| `guestlib:lib:<sid>` | sorted set of resource ids, scored by the time saved (Unix milliseconds) |
| `guestlib:pos:<sid>` | hash, resource id, a NUL and the path → JSON with the position, the duration, the watched mark and the time |

With sessions kept in the cookie there is no session id and nothing to move.

## The move

`web.GuestLibraryMiddleware` runs on every signed-in request, before the handler:
one round trip to Redis, which nearly always finds nothing. There is no flag, and
the page does not say that anything moved; the log does ("guest library merged"
with the number of torrents).

Only for an identity from the session, never from an access token (`?token=`,
API key, S3 key): the session cookie goes along with cross-site requests, so
another site could otherwise hand a visitor's library to its own token's account.

The order is: read both keys, write them in one Postgres transaction, delete
exactly what was read. A closed tab, a dead pod or a lost reply leaves the keys,
and the next request repeats the move, which changes nothing in the account.

In the account:

- a library row it already has stays as it is, name and time;
- a torrent without a `torrent_resource` row (deleted since, by a ban) is skipped;
- of two positions of a file the later one, by `updated_at`, wins;
- nothing is marked watched in `user_video_status`.

The rows are ordinary `library` and `watch_history` rows and go into the data
export (`docs/data_export.md`) as they are.
