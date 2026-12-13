-- A link's kind and host as rest-api gives them (link.kind, link.host), so
-- the library tells a clip from a direct file without asking rest-api.
-- Written when a link is added (models.AddLinkToLibrary), filled for older
-- rows by `enrich link-kinds`. NULL for torrents, uploads and a link whose
-- kind is not known; a link ID's kind and host never change.
--
-- .tx.: go-pg runs this file inside the migration's transaction, so the DDL
-- and the version bump commit together and SET LOCAL holds for the ALTER.
-- ALTER waits for every reader of torrent_resource; after 3 s it gives up
-- instead of queueing every new reader behind it.
-- No default on purpose: a nullable column without one is added without a
-- table rewrite (as 77_uploads).
SET LOCAL lock_timeout = '3s';
ALTER TABLE public.torrent_resource ADD COLUMN link_kind text, ADD COLUMN link_host text;
