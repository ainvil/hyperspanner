-- The projects on the branch main of a person's repo (projects.go), as of the last yes.
CREATE TABLE projects (
  owner uuid NOT NULL REFERENCES people,
  name  text NOT NULL,
  file  json NOT NULL, -- what its project.json says
  PRIMARY KEY (owner, name)
);
-- The machine of each project that is on one.
CREATE TABLE project_machines (
  owner   uuid NOT NULL,
  name    text NOT NULL,                     -- of the project
  machine uuid NOT NULL REFERENCES machines,
  PRIMARY KEY (owner, name),
  FOREIGN KEY (owner, name) REFERENCES projects ON DELETE CASCADE
);
