DROP INDEX IF EXISTS public.user_patreon_user_id_unique;
ALTER TABLE public."user" DROP COLUMN IF EXISTS patreon_linked_at;
