-- A mod stays at the machine and folder of its last link, so that linking that folder again gives the same mod.
ALTER TABLE mods
  ADD machine uuid NOT NULL REFERENCES machines,
  ADD folder  text NOT NULL,                -- its full path on the machine
  ADD linked  boolean NOT NULL DEFAULT true, -- the machine's runner sends builds of the folder
  ADD api     integer NOT NULL DEFAULT 0,   -- of the last build, as the next three
  ADD hash    text,
  ADD code    bytea,
  ADD changed timestamptz,                  -- when that build came
  ADD error   text,                         -- why there is no build of the files as they are now
  ADD UNIQUE (machine, folder);
