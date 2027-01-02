-- The server part of a plugin, as the other columns of its last build. Null if it has none.
ALTER TABLE plugins
  ADD server_hash text,
  ADD server_code bytea,
  -- The person's yes to it: 'link' for all that the linked folder brings until its link ends, 'build' for this build only, or null.
  ADD server_yes  text;
-- What runs the server parts of a person's plugins. Its token and its key are like those of a machine.
CREATE TABLE plugin_hosts (
  owner         uuid PRIMARY KEY REFERENCES people,
  key_hash      bytea UNIQUE,
  token_hash    bytea UNIQUE,
  token_expires timestamptz
);
