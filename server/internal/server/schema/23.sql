-- The web addresses of machines (web.go).

-- The name for an address of a machine, which stays if the person renames the machine. Only a name of a removed machine can come again.
ALTER TABLE machines ADD short_name text;
CREATE UNIQUE INDEX machines_short_name ON machines (short_name) WHERE removed IS NULL;

-- A free short name for a machine with this name. Until the transaction ends, nobody else gets one.
-- It has at most 56 characters: a part of a domain can have 63, and the largest port takes 7 of them, as in 65535--.
CREATE FUNCTION new_short_name(name text) RETURNS text LANGUAGE plpgsql AS $$
DECLARE
  base   text := rtrim(left(ltrim(regexp_replace(lower(name COLLATE "C"), '[^a-z0-9]+', '-', 'g'), '-'), 56), '-');
  free   text;
  suffix text;
  n      integer := 1;
BEGIN
  IF base = '' THEN
    base := 'machine';
  END IF;
  free := base;
  PERFORM pg_advisory_xact_lock(7203120); -- an arbitrary number
  WHILE EXISTS (SELECT FROM machines WHERE short_name = free AND removed IS NULL) LOOP
    n := n + 1;
    suffix := '-' || n;
    free := rtrim(left(base, 56 - length(suffix)), '-') || suffix;
  END LOOP;
  RETURN free;
END $$;

DO $$
DECLARE
  m record;
BEGIN
  FOR m IN SELECT id, name FROM machines WHERE removed IS NULL ORDER BY created, id LOOP
    UPDATE machines SET short_name = new_short_name(m.name) WHERE id = m.id;
  END LOOP;
END $$;

-- The logins of browsers at web addresses. Each one is for one port of one machine.
CREATE TABLE web_logins (
  secret_hash bytea PRIMARY KEY, -- of the code, then of the cookie's secret
  state_hash  bytea,             -- of the secret that the browser had at the address before the code, or null once the code is used
  browser     uuid NOT NULL REFERENCES apps,
  machine     uuid NOT NULL REFERENCES machines,
  port        integer NOT NULL,
  expires     timestamptz NOT NULL
);
