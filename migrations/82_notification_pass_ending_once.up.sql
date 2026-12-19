-- The Friends Pass ending letter (three days before a gift ends) goes out
-- once per account, ever -- see notification.SendPassEnding. A pass is in
-- the daily run's window on three runs; the first that writes the row owns
-- the letter, and this index makes every later insert fail, so neither a
-- second run nor a second pod mails it again. A gift is received once per
-- email, so one letter per account is one per gift.
CREATE UNIQUE INDEX notification_pass_ending_once_idx
    ON public.notification (user_id)
    WHERE key = 'pass-ending';
