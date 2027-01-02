-- An agent asks the person to put a project on a machine (projectrequests.go). The request goes with the answer, or once the project is on a machine.
-- One that names a machine that is removed does not count any more.
CREATE TABLE project_requests (
  owner   uuid NOT NULL,
  name    text NOT NULL,                     -- of the project
  machine uuid NOT NULL REFERENCES machines, -- where it is to go
  asker   uuid NOT NULL REFERENCES machines, -- the machine of the agent
  session text NOT NULL,                     -- of the agent
  title   text NOT NULL,                     -- of that session when it asked, or empty
  asked   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (owner, name, machine),
  FOREIGN KEY (owner, name) REFERENCES projects ON DELETE CASCADE
);
ALTER TABLE answers
  ADD project text,                     -- with the machine where it was to go, or null for a branch or a folder
  ADD place uuid REFERENCES machines;
