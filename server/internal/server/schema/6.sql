-- A machine that the server has made through a backend. One that joined with a command has none of these.
ALTER TABLE machines
  ADD backend text,  -- the name of the program that made it
  ADD size    jsonb, -- {"cpus", "memoryMiB", "diskGiB"}
  ADD wanted  text,  -- running or stopped
  ADD state   text,  -- as the server knows it: creating, joining, running, stopped or gone
  ADD error   text;  -- why the last action failed, until the machine is as wanted
