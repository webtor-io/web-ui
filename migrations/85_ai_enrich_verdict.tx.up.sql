-- The judge's answer for one found link: is the metadata entry (video_id)
-- the work in the file (path; a series: its first episode's). Asked once per
-- link, services/enrich/judge.go. model is free text: it names what gave the
-- verdict, the AI model or 'duration' (the length check, duration.go there).
--
-- FK ON DELETE CASCADE as movie/series: a purged resource takes its verdicts
-- along. Re-enrichment replaces movie and series rows and keeps media_info,
-- so it keeps these.
--
-- .tx. and lock_timeout as in 81: the foreign key takes SHARE ROW EXCLUSIVE
-- on media_info, which waits for every writer of it.
SET LOCAL lock_timeout = '3s';
CREATE TABLE ai_enrich.verdict (
	resource_id	text		NOT NULL,
	path		text		NOT NULL,
	video_id	text		NOT NULL,
	verdict		smallint	NOT NULL,	-- 1 right, 2 wrong, 3 unsure
	model		text		NOT NULL,
	created_at	timestamptz	NOT NULL DEFAULT now(),

	CONSTRAINT ai_enrich_verdict_pk PRIMARY KEY (resource_id, path, video_id),
	CONSTRAINT ai_enrich_verdict_media_info_fk FOREIGN KEY (resource_id)
		REFERENCES public.media_info (resource_id) ON DELETE CASCADE,
	CONSTRAINT ai_enrich_verdict_known CHECK (verdict IN (1, 2, 3))
);
