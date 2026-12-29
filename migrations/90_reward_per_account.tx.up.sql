-- Tries are counted by account alone. An address says too little about who is
-- behind it, and a wrong guess would refuse a try to somebody who has one.
--
-- .tx. and lock_timeout as in 88. A pod of the image before this one cannot
-- read reward afterwards: its Vault pages and pledges fail, for members too,
-- until it is replaced. An image from before 88 knows nothing of reward and
-- runs on this schema as it is: leave the migrations alone when going back to
-- one (its own down would take the columns of 87).
SET LOCAL lock_timeout = '3s';
ALTER TABLE public.reward DROP COLUMN email_norm;
