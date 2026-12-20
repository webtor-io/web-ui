-- Back to one row per number: of a film and a series sharing one, the one
-- written last stays, as the number-only upsert left it.
SET LOCAL lock_timeout = '3s';
DELETE FROM tmdb.info a USING tmdb.info b
WHERE a.tmdb_id = b.tmdb_id AND a.type <> b.type
  AND (a.updated_at, a.type) < (b.updated_at, b.type);
ALTER TABLE tmdb.info
	DROP CONSTRAINT info_pkey,
	ADD CONSTRAINT info_pkey PRIMARY KEY (tmdb_id);
