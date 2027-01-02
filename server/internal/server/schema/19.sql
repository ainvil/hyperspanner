-- The machine part of a plugin, in the same way as its server part. The person's yes to one does not count for the other.
ALTER TABLE plugins
  ADD machine_hash text,
  ADD machine_code bytea,
  ADD machine_yes  text;
ALTER TABLE linked_folders
  ADD machine_hash text,
  ADD machine_code bytea,
  ADD machine_yes  text;
