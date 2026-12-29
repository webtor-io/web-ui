-- The kinds come back switched off. While an account or an address has two
-- rewards of a kind this fails and the version stays 89: no row is dropped.
SET LOCAL lock_timeout = '3s';
COMMENT ON COLUMN public.reward.kind IS NULL;
ALTER TABLE public.reward
	DROP CONSTRAINT reward_kind_check,
	ALTER COLUMN kind TYPE text USING CASE kind WHEN 1 THEN 'vault' WHEN 2 THEN 'film' WHEN 3 THEN 'stremio' END;
CREATE TABLE public.reward_kind (
	kind	text	NOT NULL,
	enabled	bool	DEFAULT true NOT NULL,
	days	int	NOT NULL CHECK (days > 0),
	max_gb	int	NULL,

	CONSTRAINT reward_kind_pk PRIMARY KEY (kind)
);
INSERT INTO public.reward_kind (kind, enabled, days) SELECT kind, false, max(days) FROM public.reward GROUP BY kind;
DROP INDEX public.reward_user_id_idx, public.reward_email_norm_idx;
ALTER TABLE public.reward
	DROP COLUMN content_id,
	DROP COLUMN days,
	DROP COLUMN rate,
	ADD CONSTRAINT reward_user_kind_unique UNIQUE (user_id, kind),
	ADD CONSTRAINT reward_email_kind_unique UNIQUE (email_norm, kind),
	ADD CONSTRAINT reward_kind_fk FOREIGN KEY (kind) REFERENCES public.reward_kind (kind);
