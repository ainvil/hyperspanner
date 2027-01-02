import { once } from "node:events";
import { type AddressInfo, connect, createServer } from "node:net";

/**
 * A port of 127.0.0.1 on which a program of a test can listen, and listen again after a restart. Until `release`, Linux
 * gives the port to nobody who asks for a free one.
 */
export async function ownPort(): Promise<{ port: number; release: () => void }> {
  // Node cannot bind a socket without listening on it or connecting it, so this one has a connection to hold the port.
  const peer = createServer((socket) => socket.resume()).listen(0, "127.0.0.1");
  await once(peer, "listening");
  // With `localAddress`, Node binds the socket before it connects, and sets SO_REUSEADDR. Node and Go set that on the
  // sockets that listen too, and only with it on both can a program listen on the port beside this socket.
  const { port: target } = peer.address() as AddressInfo;
  const holder = connect({ port: target, host: "127.0.0.1", localAddress: "127.0.0.1" });
  await Promise.all([once(peer, "connection"), once(holder, "connect")]);
  peer.close(); // the connection stays
  return { port: holder.localPort as number, release: () => holder.destroy() };
}
