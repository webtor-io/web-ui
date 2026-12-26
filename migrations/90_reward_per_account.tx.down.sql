-- The address as the account has it now, not folded: the rows only have to
-- satisfy the column.
SET LOCAL lock_timeout = '3s';
ALTER TABLE public.reward ADD COLUMN email_norm text NULL;
UPDATE public.reward r SET email_norm = lower(u.email) FROM public."user" u WHERE u.user_id = r.user_id;
ALTER TABLE public.reward ALTER COLUMN email_norm SET NOT NULL;
CREATE INDEX reward_email_norm_idx ON public.reward (email_norm);
