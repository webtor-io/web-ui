SET LOCAL lock_timeout = '3s';
ALTER TABLE public.user_settings DROP COLUMN IF EXISTS onboarding_hidden_at;
ALTER TABLE public."user" DROP COLUMN IF EXISTS onboarding_done_at;
