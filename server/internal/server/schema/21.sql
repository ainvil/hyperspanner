-- A branch asks the person to let main move to its commit, until they say no to that commit. The next push asks again.
ALTER TABLE branches
  ADD pushed  timestamptz NOT NULL DEFAULT now(), -- when its commit came
  ADD refused boolean NOT NULL DEFAULT false;     -- the person has said no to its commit
-- A folder that an agent asks the person to link. The request goes with the answer.
CREATE TABLE link_requests (
  machine uuid NOT NULL REFERENCES machines,
  folder  text NOT NULL, -- its full path, as the machine's runner has found it
  owner   uuid NOT NULL REFERENCES people,
  session text NOT NULL, -- of the agent
  title   text NOT NULL, -- of that session when it asked, or empty
  asked   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (machine, folder)
);
-- The person's last answers, from which the agents learn them (requests.go).
CREATE TABLE answers (
  id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  owner    uuid NOT NULL REFERENCES people,
  machine  uuid NOT NULL REFERENCES machines, -- that asked
  branch   text, -- with its commit, or null for a folder
  commit   text,
  folder   text,
  yes      boolean NOT NULL,
  answered timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ON answers (owner, id);
