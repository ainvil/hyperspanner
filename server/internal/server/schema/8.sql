-- After how many minutes a machine that the server has made goes to sleep if nothing needs it. 0 stands for never.
ALTER TABLE people
  ADD sleep_after integer NOT NULL DEFAULT 30;
ALTER TABLE machines
  ADD sleep_after integer, -- null for the person's own setting
  -- The server has begun to start the machine, and does not know yet whether that worked.
  ADD starting boolean NOT NULL DEFAULT false;
