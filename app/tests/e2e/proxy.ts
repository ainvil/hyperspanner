import { connect, createServer, type Server, type Socket } from "node:net";
import { setTimeout as wait } from "node:timers/promises";

/** The network between the server and one of its sides, which a test can cut. */
export class Network {
  private server: Server;
  private pairs = new Set<[Socket, Socket]>();
  private when: { text: string; passes: boolean } | null = null;
  private change: [what: RegExp, by: string] | null = null;
  isDown = false;
  /** Lets 1 MB per second through from the server, as over a bad line. */
  isSlow = false;
  /** How many ms later what the server sends arrives. */
  delay = 0;

  /** `target`: the server's port. */
  constructor(target: number) {
    this.server = createServer((near) => {
      if (this.isDown) return void near.destroy();
      const far = connect(target, "127.0.0.1");
      const pair: [Socket, Socket] = [near, far];
      this.pairs.add(pair);
      for (const [from, to] of [pair, pair.toReversed() as [Socket, Socket]]) {
        let last = "";
        let arrival = Promise.resolve();
        const pass = (data: Buffer) => {
          if (from !== far || (!this.isSlow && !this.delay)) return void to.write(data);
          // Each piece waits for the ones before it.
          const turn = arrival.then(() => wait(this.isSlow ? data.length / 1000 : 0));
          arrival = Promise.all([turn, wait(this.delay)]).then(() => void to.write(data));
        };
        from.on("data", (data) => {
          // The server does not mask what it sends, so its records can be read here. One may come in two pieces.
          last = last.slice(-100) + data.toString("latin1");
          const cut = from === far && this.when && last.includes(this.when.text) ? this.when : null;
          const changed = this.change && Buffer.from(data.toString("latin1").replace(...this.change), "latin1");
          if (!this.isDown && (!cut || cut.passes)) pass(changed ?? data);
          if (cut) this.cut();
        });
        from.on("error", () => {});
        from.on("close", () => {
          if (this.isDown) return; // nobody hears of it
          to.destroy();
          this.pairs.delete(pair);
        });
      }
    });
  }

  async listen(): Promise<string> {
    await new Promise<void>((r) => this.server.listen(0, "127.0.0.1", r));
    return `http://127.0.0.1:${(this.server.address() as { port: number }).port}`;
  }

  /** From now on, nothing gets through. As with a real network, no side is told. */
  cut(): void {
    this.isDown = true;
    this.when = null;
  }

  /** The same, but each side is told, as if its computer had lost the network. */
  breakOff(): void {
    this.cut();
    this.endAll();
  }

  /** From now on, replaces text of the same length in what the server sends, or ends that with null. */
  replace(change: [what: RegExp, by: string] | null): void {
    this.change = change;
  }

  /** Cuts the network once the server sends this text. `passes`: that piece still arrives. */
  cutAt(text: string, passes: boolean): void {
    this.when = { text, passes };
  }

  restore(): void {
    this.endAll();
    this.isDown = false;
  }

  close(): void {
    this.endAll();
    this.server.close();
  }

  private endAll(): void {
    for (const pair of this.pairs) for (const socket of pair) socket.destroy();
    this.pairs.clear();
  }
}
