-- What the machine's runner sent last about its sessions, or null before that. Each list raises the version.
ALTER TABLE machines
  ADD sessions         json,
  ADD sessions_version bigint NOT NULL DEFAULT 0;
