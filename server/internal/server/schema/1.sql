CREATE TABLE people (
  id     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  issuer text NOT NULL, -- the login provider
  sub    text NOT NULL, -- its name for the person
  UNIQUE (issuer, sub)
);

-- A person whom the provider has just signed in, and whose app has no token yet.
CREATE TABLE signins (
  secret_hash bytea PRIMARY KEY,     -- of the confirmation page's secret, then of the app's code
  confirmed   boolean NOT NULL DEFAULT false, -- the person has said yes, so the secret is the app's code
  state_hash  bytea NOT NULL,        -- of the state in the browser's cookie
  person      uuid NOT NULL REFERENCES people,
  app_name    text NOT NULL,
  port        integer NOT NULL,      -- where the app listens on 127.0.0.1
  challenge   text NOT NULL,         -- of the app's own PKCE pair
  expires     timestamptz NOT NULL
);

CREATE TABLE apps (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  owner      uuid NOT NULL REFERENCES people,
  name       text NOT NULL,
  token_hash bytea NOT NULL UNIQUE,  -- also of a removed app, which gets told that it was removed
  created    timestamptz NOT NULL DEFAULT now(),
  used       timestamptz NOT NULL DEFAULT now(),
  removed    timestamptz
);

CREATE TABLE machines (
  id      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  owner   uuid NOT NULL REFERENCES people,
  name    text NOT NULL,
  created timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE mods (
  id      uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  owner   uuid NOT NULL REFERENCES people,
  name    text NOT NULL,
  created timestamptz NOT NULL DEFAULT now()
);
