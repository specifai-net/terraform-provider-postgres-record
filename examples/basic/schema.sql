CREATE TABLE IF NOT EXISTS public.applications (
  id       text PRIMARY KEY,
  name     text NOT NULL,
  enabled  boolean NOT NULL,
  revision integer NOT NULL,
  settings jsonb NOT NULL DEFAULT '{}'::jsonb
);
