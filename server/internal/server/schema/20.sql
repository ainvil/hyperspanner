-- Each machine that has or had a project, so that the apps know which sessions are of the project after it has moved.
CREATE TABLE project_history (
  owner   uuid NOT NULL,
  name    text NOT NULL,                     -- of the project
  machine uuid NOT NULL REFERENCES machines,
  PRIMARY KEY (owner, name, machine),
  FOREIGN KEY (owner, name) REFERENCES projects ON DELETE CASCADE
);
INSERT INTO project_history SELECT owner, name, machine FROM project_machines;
