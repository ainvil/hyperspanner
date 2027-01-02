-- The part of a plugin for the agent, in the same way as its machine part: an archive with the folder that pi loads.
-- The tools are those of the server part and the machine part, as the plugin.json of the build has them.
ALTER TABLE plugins
  ADD agent_hash text,
  ADD agent_code bytea,
  ADD agent_yes  text,
  ADD tools      json;
ALTER TABLE linked_folders
  ADD agent_hash text,
  ADD agent_code bytea,
  ADD agent_yes  text,
  ADD tools      json;
