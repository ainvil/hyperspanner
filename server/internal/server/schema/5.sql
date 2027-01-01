-- The person lets the machine's runner connect to their other machines. A new token takes this back, since another computer may use it.
ALTER TABLE machines ADD reaches_others boolean NOT NULL DEFAULT false;
