-- The AI's reading of a pack of films as a whole: which files are which film
-- or series (models/ai_enrich/pack.go, Work). An empty array is an answer
-- too. Asked once per resource, services/enrich/pack.go.
--
-- FK, .tx. and lock_timeout as in 85: a purged resource takes its row along,
-- re-enrichment keeps it.
SET LOCAL lock_timeout = '3s';
CREATE TABLE ai_enrich.pack (
	resource_id	text		NOT NULL,
	works		jsonb		NOT NULL,
	model		text		NOT NULL,
	created_at	timestamptz	NOT NULL DEFAULT now(),

	CONSTRAINT ai_enrich_pack_pk PRIMARY KEY (resource_id),
	CONSTRAINT ai_enrich_pack_media_info_fk FOREIGN KEY (resource_id)
		REFERENCES public.media_info (resource_id) ON DELETE CASCADE
);
