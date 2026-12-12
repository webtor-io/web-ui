SET LOCAL lock_timeout = '3s';
ALTER TABLE public.torrent_resource DROP COLUMN IF EXISTS link_kind, DROP COLUMN IF EXISTS link_host;
