// Passes each connection on: `node forward.mjs <from> <to>`. Each is a port of 127.0.0.1 or the path of a Unix socket.
// Two of these lead from a container without a network to a server on this computer, which needs no open port for it.

import { connect, createServer } from "node:net";

const place = (text) => (text?.startsWith("/") ? { path: text } : { port: Number(text), host: "127.0.0.1" });
const [from, to] = process.argv.slice(2).map(place);

createServer({ allowHalfOpen: true }, (near) => {
  const far = connect({ ...to, allowHalfOpen: true });
  near.pipe(far).pipe(near);
  near.on("error", () => far.destroy());
  far.on("error", () => near.destroy());
}).listen(from, () => console.log("listening"));
