-- Tries are counted by account alone. An address says too little about who is
-- behind it, and a wrong guess would refuse a try to somebody who has one.
--
-- .tx. and lock_timeout as in 88. A pod of the image before this one cannot
-- read reward afterwards: its Vault pages and pledges fail, for members too,
-- until it is replaced. To go back to that image, run the down first.
SET LOCAL lock_timeout = '3s';
ALTER TABLE public.reward DROP COLUMN email_norm;
