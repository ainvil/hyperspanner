-- When the scripts of the projects run (projects.go). All times are in days, and 0 is never.
ALTER TABLE people
  ADD update_every          integer NOT NULL DEFAULT 7,
  ADD personal_update_every integer; -- of the folder personal/. Null for the person's own setting
ALTER TABLE projects
  ADD update_every integer,               -- null for the person's own setting
  ADD folder text NOT NULL DEFAULT '';    -- the hash of its folder on main
ALTER TABLE repos
  ADD personal text NOT NULL DEFAULT '', -- the hash of the folder personal/ on main, or empty
  ADD shared   text;                     -- one of the folders that projects can share. Null until the server has read main for these columns
-- The person's last request for an update, as an ID.
ALTER TABLE machines ADD update_asked text NOT NULL DEFAULT '';
ALTER TABLE project_machines
  ADD update_asked text NOT NULL DEFAULT '',
  ADD leaving jsonb; -- how far the project is on its way off the machine (leaving.go)
-- A project leaves its machine before it can leave main.
ALTER TABLE project_machines
  DROP CONSTRAINT project_machines_owner_name_fkey,
  ADD FOREIGN KEY (owner, name) REFERENCES projects;
