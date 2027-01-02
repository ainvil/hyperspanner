-- What the server part of a plugin keeps.
CREATE TABLE plugin_store (
  plugin uuid NOT NULL REFERENCES plugins ON DELETE CASCADE,
  key    text NOT NULL,
  -- JSON as the plugin has written it. The type json would refuse some of it, such as what is nested very deeply.
  value  text NOT NULL,
  PRIMARY KEY (plugin, key)
);
