-- The plugins that the person has turned off. One that goes and comes back is still off, unless the person has removed it.
CREATE TABLE plugins_off (
  owner  uuid NOT NULL REFERENCES people,
  plugin text NOT NULL, -- the ID
  PRIMARY KEY (owner, plugin)
);
-- The source of the last build of a linked folder, which the person can publish. Each runner sends it again, since the server lacks it so far.
ALTER TABLE linked_folders ADD archive bytea;
UPDATE linked_folders SET source = NULL;
