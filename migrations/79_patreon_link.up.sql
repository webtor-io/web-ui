ALTER TABLE public."user" ADD COLUMN IF NOT EXISTS patreon_linked_at timestamptz;
CREATE UNIQUE INDEX IF NOT EXISTS user_patreon_user_id_unique ON public."user" (patreon_user_id) WHERE patreon_user_id IS NOT NULL;
