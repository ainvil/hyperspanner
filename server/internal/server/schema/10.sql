-- A browser in which the person has signed in to the server's pages. Its token is the secret in its cookie, which works for the pages only.
ALTER TABLE apps ADD browser boolean NOT NULL DEFAULT false;
