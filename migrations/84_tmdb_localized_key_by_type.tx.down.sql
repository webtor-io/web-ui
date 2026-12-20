-- Back to one row per number and language: the one written last stays.
SET LOCAL lock_timeout = '3s';
DELETE FROM tmdb.localized a USING tmdb.localized b
WHERE a.tmdb_id = b.tmdb_id AND a.lang = b.lang AND a.type <> b.type
  AND (a.updated_at, a.type) < (b.updated_at, b.type);
ALTER TABLE tmdb.localized
	DROP CONSTRAINT localized_pkey,
	ADD CONSTRAINT localized_pkey PRIMARY KEY (tmdb_id, lang),
	DROP COLUMN type;
