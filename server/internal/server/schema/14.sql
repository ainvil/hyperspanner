-- The Git repo of a person (repo.go), which holds the source of their plugins. It replaces the versions.
DROP TABLE versions;
CREATE TABLE repos (
  owner  uuid PRIMARY KEY REFERENCES people,
  main   text,           -- the commit of the branch main, or null before the first yes
  pack   bytea NOT NULL, -- all objects, in Git's format for packs
  number bigint NOT NULL -- each change of the repo raises it
);
ALTER TABLE repos ALTER pack SET STORAGE EXTERNAL; -- it is compressed already
-- The other branches, each of which asks the person to let main move to its commit.
CREATE TABLE branches (
  owner   uuid NOT NULL REFERENCES repos,
  name    text NOT NULL,
  commit  text NOT NULL,
  machine uuid NOT NULL REFERENCES machines,  -- whose key pushed it
  PRIMARY KEY (owner, name)
);

-- A folder that runs in place of what main has for the plugin. Its columns from api to changed are of its last build.
CREATE TABLE linked_folders (
  owner   uuid NOT NULL REFERENCES people,
  plugin  text NOT NULL,                     -- the ID
  machine uuid NOT NULL REFERENCES machines,
  folder  text NOT NULL,                     -- its full path on the machine
  name    text NOT NULL,
  api     integer NOT NULL DEFAULT 0,
  source  text,                              -- the hash of the source
  hash    text,
  code    bytea,
  changed timestamptz,
  error   text,                              -- why there is no build of the files as they are now
  server_hash text,
  server_code bytea,
  -- The person's yes to the server part: 'link' for all that the folder brings, 'build' for this build only, or null.
  server_yes  text,
  created timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (owner, plugin),
  UNIQUE (machine, folder)
);

-- A plugin from here on is what main has, or the last build of a mod, for which the server has no source.
-- Its ID is the name of its folder, unless two have the same.
DELETE FROM plugins WHERE changed IS NULL;
ALTER TABLE plugins DROP CONSTRAINT mods_pkey, ALTER id DROP DEFAULT, ALTER id TYPE text;
WITH folders AS (
  SELECT id, left(trim(BOTH '-_' FROM regexp_replace(lower(regexp_replace(folder, '^.*/', '')), '[^a-z0-9_-]+', '-', 'g')), 64) AS name, owner
  FROM plugins)
UPDATE plugins SET id = folders.name FROM folders
WHERE plugins.id = folders.id AND folders.name <> ''
  AND (SELECT count(*) FROM folders other WHERE other.owner = folders.owner AND other.name = folders.name) = 1;
ALTER TABLE plugins
  ADD PRIMARY KEY (owner, id),
  DROP machine, DROP folder, DROP linked, DROP error, DROP version, DROP draft,
  ALTER changed SET NOT NULL;
-- Here a yes is for the build: the person has said it to the commit on main, or to the mod.
UPDATE plugins SET server_yes = CASE WHEN server_hash IS NOT NULL THEN 'build' END WHERE server_yes IS NOT NULL;
