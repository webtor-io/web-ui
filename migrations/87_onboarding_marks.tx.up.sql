-- Two marks that let a page skip the onboarding checklist, and its progress
-- query, without a time limit. onboarding_hidden_at is the person's own
-- choice, undone in the same way it was made, so it lives with the other
-- preferences. onboarding_done_at is written when nothing is left that the
-- account can do; it is on "user" because that row is already loaded on every
-- signed-in request. NULL means no mark.
--
-- .tx. and lock_timeout as in 80: signed-in requests read both tables, and an
-- ALTER waits for the readers and holds up new ones. After 3 s it gives up
-- and the version stays 86. "user" goes second so that its lock is not held
-- while the ALTER of user_settings waits.
-- No defaults: a nullable column without one needs no table rewrite.
SET LOCAL lock_timeout = '3s';
ALTER TABLE public.user_settings ADD COLUMN onboarding_hidden_at timestamptz NULL;
ALTER TABLE public."user" ADD COLUMN onboarding_done_at timestamptz NULL;
