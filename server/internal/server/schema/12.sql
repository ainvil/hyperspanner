-- A mod has become a plugin. Its columns api, hash and code are of the build that the apps load.
ALTER TABLE mods RENAME TO plugins;
ALTER TABLE plugins
  ADD version integer, -- the number of the version that was built, or null for the build of a mod, whose source the server never had
  ADD draft   integer; -- the version that the next save in the linked folder replaces, or null if that save makes a new one
-- The source of a plugin, of which the server keeps the last versions. The build of one comes from its source alone.
CREATE TABLE versions (
  plugin  uuid NOT NULL REFERENCES plugins ON DELETE CASCADE,
  number  integer NOT NULL,
  hash    text NOT NULL,                      -- the SHA-256 of the source's content
  source  bytea NOT NULL,                     -- the archive (server/docs/protocol.md)
  machine uuid NOT NULL REFERENCES machines,  -- whose runner sent it
  created timestamptz NOT NULL DEFAULT now(), -- when it came
  PRIMARY KEY (plugin, number),
  UNIQUE (plugin, hash)
);
-- The person has agreed to what a mod can do, which was less.
UPDATE plugins SET linked = false, error = NULL;
