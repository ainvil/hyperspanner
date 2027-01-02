-- What the server part of a plugin keeps on the server (plugincalls.go).
CREATE TABLE plugin_store (
  owner  uuid NOT NULL REFERENCES people,
  plugin text NOT NULL, -- the ID
  key    text NOT NULL,
  value  text NOT NULL, -- JSON, as the plugin has written it
  PRIMARY KEY (owner, plugin, key)
);

-- It goes with the plugin, once neither main nor a linked folder has it: another plugin can get the same ID later.
CREATE FUNCTION end_plugin_store() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
  gone text;
BEGIN
  IF TG_TABLE_NAME = 'plugins' THEN gone := OLD.id; ELSE gone := OLD.plugin; END IF;
  -- One after the other for each person, also with setStored. Otherwise two removals at the same time could each see what the other one removes.
  -- A transaction that changes anything else does that before, so that no two wait for each other.
  PERFORM FROM people WHERE id = OLD.owner FOR NO KEY UPDATE;
  DELETE FROM plugin_store s WHERE s.owner = OLD.owner AND s.plugin = gone
    AND NOT EXISTS (SELECT FROM plugins p WHERE p.owner = s.owner AND p.id = s.plugin)
    AND NOT EXISTS (SELECT FROM linked_folders l WHERE l.owner = s.owner AND l.plugin = s.plugin);
  RETURN NULL;
END $$;
CREATE TRIGGER end_store AFTER DELETE ON plugins FOR EACH ROW EXECUTE FUNCTION end_plugin_store();
CREATE TRIGGER end_store AFTER DELETE ON linked_folders FOR EACH ROW EXECUTE FUNCTION end_plugin_store();
