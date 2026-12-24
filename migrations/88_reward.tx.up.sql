-- Rewards: a paid feature an account may use free for a few days, once. One
-- row per account and kind, and one per address and kind: email_norm is the
-- address with a mailbox's aliases folded into one, computed in Go.
--
-- ends_at NULL: started, and its days do not run yet (a Vault copy that is
-- still being fetched); in the past: over, and the row stays, so there is no
-- second one. resource_id has no foreign key on purpose: the row outlives
-- the resource. nx_bucket is the next-steps bucket of the browser that
-- started it, NULL when it had none.
--
-- reward_kind.enabled = false stops new rewards of the kind; the started
-- ones run to their end.
--
-- .tx. and lock_timeout as in 81: the foreign key waits for every writer of
-- "user". After 3 s it gives up and the version stays 87.
SET LOCAL lock_timeout = '3s';
CREATE TABLE public.reward_kind (
	kind	text	NOT NULL,
	enabled	bool	DEFAULT true NOT NULL,
	days	int	NOT NULL CHECK (days > 0),
	max_gb	int	NULL,

	CONSTRAINT reward_kind_pk PRIMARY KEY (kind)
);
INSERT INTO public.reward_kind (kind, enabled, days, max_gb) VALUES ('vault', true, 3, 20);

CREATE TABLE public.reward (
	reward_id	uuid		DEFAULT uuid_generate_v4() NOT NULL,
	user_id		uuid		NOT NULL,
	kind		text		NOT NULL,
	resource_id	text		NULL,
	started_at	timestamptz	DEFAULT now() NOT NULL,
	ends_at		timestamptz	NULL,
	email_norm	text		NOT NULL,
	nx_bucket	smallint	NULL CHECK (nx_bucket BETWEEN 0 AND 99),

	CONSTRAINT reward_pk PRIMARY KEY (reward_id),
	CONSTRAINT reward_user_kind_unique UNIQUE (user_id, kind),
	CONSTRAINT reward_email_kind_unique UNIQUE (email_norm, kind),
	CONSTRAINT reward_user_fk FOREIGN KEY (user_id) REFERENCES public."user" (user_id) ON DELETE CASCADE,
	CONSTRAINT reward_kind_fk FOREIGN KEY (kind) REFERENCES public.reward_kind (kind)
);
