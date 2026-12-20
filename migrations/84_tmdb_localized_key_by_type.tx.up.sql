-- The localized title, plot and names of a TMDB number, like tmdb.info (83),
-- belong to one of two titles: the type joins the key.
--
-- A stored row takes the type of the tmdb.info row with its number, the
-- one it was fetched for unless that row was overwritten by the other type.
-- For a number some cached search reads as the other type, which is how an
-- overwrite shows, that is not known: those rows go (13k of 268k in Dec
-- 2026) and are fetched again when next shown.
--
-- The default fills the column without a table rewrite and goes once the
-- rows have their type; only series rows are written.
SET LOCAL lock_timeout = '3s';
ALTER TABLE tmdb.localized ADD COLUMN type smallint NOT NULL DEFAULT 1;
UPDATE tmdb.localized l SET type = 2
FROM tmdb.info i
WHERE i.tmdb_id = l.tmdb_id AND i.type = 2;
DELETE FROM tmdb.localized
WHERE tmdb_id IN (
	SELECT q.tmdb_id FROM tmdb.query q JOIN tmdb.info i USING (tmdb_id)
	WHERE q.type <> i.type
);
ALTER TABLE tmdb.localized
	ALTER COLUMN type DROP DEFAULT,
	DROP CONSTRAINT localized_pkey,
	ADD CONSTRAINT localized_pkey PRIMARY KEY (tmdb_id, type, lang);
