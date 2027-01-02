-- Whether the machine's runner had a connection when a server last knew it. A server that stops or crashes leaves it as it is,
-- so that the next one does not take the return of each runner for a new connection (events.go).
ALTER TABLE machines ADD connected boolean NOT NULL DEFAULT false;
