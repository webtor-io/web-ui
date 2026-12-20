-- TMDB numbers films and series independently: movie/130853 and tv/130853
-- are two titles. Keyed on the number alone, a fetch of one type overwrote
-- the row of the other, and every search cached under the overwritten type
-- (tmdb.query keeps the number and the type) resolved to the other title:
-- in Dec 2026 5.9k cached searches pointed at a row of the other type, and
-- 8.3k series resources showed a film's title, poster and plot. The row is
-- the pair now; the overwritten type is fetched again when next asked for.
--
-- .tx.: the ALTER commits with the version bump or not at all. It rebuilds
-- the primary key's index under an exclusive lock (180k rows, about a
-- second); after 3 s of waiting for a reader it gives up instead of queueing
-- every later reader behind it.
SET LOCAL lock_timeout = '3s';
ALTER TABLE tmdb.info
	DROP CONSTRAINT info_pkey,
	ADD CONSTRAINT info_pkey PRIMARY KEY (tmdb_id, type);
