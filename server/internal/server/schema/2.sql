ALTER TABLE machines
  ADD key_hash      bytea UNIQUE, -- of its runner's key, also of a removed machine, whose runner gets told so
  ADD token_hash    bytea UNIQUE, -- of the token that the next runner exchanges for a key
  ADD token_expires timestamptz,
  ADD removed       timestamptz;
