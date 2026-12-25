-- The terms come with the claims, so reward_kind goes. A reward keeps the days
-- and the rate (Mbit/s) it was started on. How many of a kind an account may
-- have Start counts under a lock. content_id: the file or the title it is on.
-- kind becomes a number: models.RewardKind is the dictionary. A kind without a
-- number here is refused, not guessed.
--
-- .tx. and lock_timeout as in 88: the ALTER waits for every reader of reward.
-- After 3 s it gives up and the version stays 88.
SET LOCAL lock_timeout = '3s';
ALTER TABLE public.reward
	DROP CONSTRAINT reward_kind_fk,
	DROP CONSTRAINT reward_user_kind_unique,
	DROP CONSTRAINT reward_email_kind_unique,
	ADD COLUMN content_id	text		NULL,
	ADD COLUMN days		smallint	NULL CHECK (days > 0),
	ADD COLUMN rate		bigint		NULL CHECK (rate > 0);
UPDATE public.reward r SET days = k.days FROM public.reward_kind k WHERE k.kind = r.kind;
ALTER TABLE public.reward
	ALTER COLUMN days SET NOT NULL,
	ALTER COLUMN kind TYPE smallint USING CASE kind WHEN 'vault' THEN 1 END,
	ADD CONSTRAINT reward_kind_check CHECK (kind > 0);
COMMENT ON COLUMN public.reward.kind IS '1 vault, 2 film, 3 stremio (models.RewardKind)';
DROP TABLE public.reward_kind;
CREATE INDEX reward_user_id_idx ON public.reward (user_id);
CREATE INDEX reward_email_norm_idx ON public.reward (email_norm);
