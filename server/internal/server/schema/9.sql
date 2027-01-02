-- How far the deletion of a machine is that the server has made, and what would be lost with it (deletion.go). Null if nobody has asked for it.
ALTER TABLE machines
  ADD deletion jsonb;
