-- Collections: a user's private, flat, many-to-many sets of library rows
-- (design: product research "library-collections-2026-12-12", §4, §6). An
-- item is a whole library row; deleting the row from the library, by any
-- path (remove, ban, stoplist, account), takes it out of every collection by
-- cascade, and nothing done to a collection touches the library.
--
-- .tx. and lock_timeout as in 80: the foreign keys take SHARE ROW EXCLUSIVE
-- on "user" and library, which waits for every writer of them (readers do
-- not conflict); after 3 s it gives up, the version stays 80 and the pod's
-- restart retries, instead of queueing every later write behind it.
SET LOCAL lock_timeout = '3s';
CREATE TABLE public.collection (
  collection_id uuid DEFAULT uuid_generate_v4() NOT NULL,
  user_id       uuid NOT NULL,
  name          text NOT NULL,   -- as given, validated by models.CollectionName
  name_key      text NOT NULL,   -- lower(NFC(name)), computed in Go
  created_at    timestamptz DEFAULT now() NOT NULL,
  -- hierarchy later: parent_id uuid NULL, FK (parent_id, user_id) -> collection ON DELETE CASCADE;
  -- collection_name_uq then becomes unique per (user_id, parent_id, name_key)
  CONSTRAINT collection_pk       PRIMARY KEY (collection_id),
  CONSTRAINT collection_owner_uq UNIQUE (collection_id, user_id),
  CONSTRAINT collection_name_uq  UNIQUE (user_id, name_key),
  CONSTRAINT collection_user_fk  FOREIGN KEY (user_id) REFERENCES public."user"(user_id) ON DELETE CASCADE
);
CREATE TABLE public.collection_item (
  collection_id uuid NOT NULL,
  user_id       uuid NOT NULL,
  resource_id   text NOT NULL,
  created_at    timestamptz DEFAULT now() NOT NULL,
  CONSTRAINT collection_item_pk PRIMARY KEY (collection_id, resource_id),
  CONSTRAINT collection_item_collection_fk FOREIGN KEY (collection_id, user_id)   -- never crosses users
    REFERENCES public.collection (collection_id, user_id) ON DELETE CASCADE,
  CONSTRAINT collection_item_library_fk FOREIGN KEY (user_id, resource_id)        -- every library DELETE cascades
    REFERENCES public.library (user_id, resource_id) ON DELETE CASCADE
);
CREATE INDEX collection_item_library_idx ON public.collection_item (user_id, resource_id);
