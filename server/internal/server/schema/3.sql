-- The app gets its code at the address of its own scheme, and no longer listens on a port.
ALTER TABLE signins DROP port;
