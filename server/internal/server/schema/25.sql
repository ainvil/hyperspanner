-- The repo on another server to which a person's main goes too (remote.go). The login for it is in a file, and never here.
CREATE TABLE remotes (
  owner   uuid PRIMARY KEY REFERENCES people,
  address text NOT NULL,
  looked  timestamptz,                        -- when the server last saw the commit of the remote's main
  commit  text,                               -- that commit, or null if the remote has no main
  pushed  timestamptz,                        -- when the server last moved it
  problem text NOT NULL DEFAULT '',           -- why the last try failed, or what the person has to do
  due     timestamptz NOT NULL DEFAULT now()  -- when the server looks again
);
-- The branch with what others have pushed to the remote comes from no machine, and neither does the request for it.
ALTER TABLE branches ALTER machine DROP NOT NULL;
ALTER TABLE answers  ALTER machine DROP NOT NULL;
