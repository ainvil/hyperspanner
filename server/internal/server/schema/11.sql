-- What agents ask for (agents.go).
ALTER TABLE machines
  -- The ID that an agent's request to create the machine had, so that a repeat does not create another one.
  ADD attempt text UNIQUE,
  -- The person has said no to an agent that asked to delete the machine, and no agent has asked since.
  ADD kept boolean NOT NULL DEFAULT false;
