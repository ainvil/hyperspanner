import { type ChildProcess, spawn } from "node:child_process";
import { LineFramer, MAX_RECORD_BYTES } from "../../../host/src/framing.ts";
import type { Command } from "./settings.ts";

/** The connection to the runner, as the client sees it. */
export interface Link {
  /** Connects, now and again each time after the connection has ended. */
  start(): void;
  stop(): void;
  send(rec: object): void;
}

export type LinkEvents = {
  record(rec: unknown): void;
  /** The connection has ended, or did not come about. */
  down(error: string): void;
};

/** The waits before the next tries. The last one repeats. */
const RETRY_MS = [500, 1000, 2000, 5000];

/** The runner's records over the input and output of a program, such as ssh. */
export class ProcessLink implements Link {
  private command: Command;
  private events: LinkEvents;
  private child: ChildProcess | null = null;
  private retry: NodeJS.Timeout | undefined;
  private failures = 0;

  constructor(command: Command, events: LinkEvents) {
    this.command = command;
    this.events = events;
  }

  start(): void {
    this.stop();
    const child = spawn(this.command.file, this.command.args, { stdio: "pipe" });
    this.child = child;
    let stderr = "";
    const ended = (why: string) => {
      if (this.child !== child) return; // stopped, or this is the second event of the same end
      this.child = null;
      child.kill();
      this.events.down(stderr.trim().slice(-500) || why);
      this.retry = setTimeout(() => this.start(), RETRY_MS[Math.min(this.failures++, RETRY_MS.length - 1)]);
    };
    child.once("error", (e) => ended(e.message));
    child.once("close", (code) => ended(`the connection ended (${code ?? "killed"})`));
    child.stdin.on("error", () => {}); // it has ended, which `close` tells
    child.stderr.on("data", (d) => {
      stderr = (stderr + d).slice(-4000);
    });
    const framer = new LineFramer(MAX_RECORD_BYTES + 1024); // the runner wraps a host's record
    framer.onLine = (line) => {
      if (this.child !== child) return;
      let rec: unknown;
      try {
        rec = JSON.parse(line);
      } catch {
        return; // what a start file of the remote shell printed
      }
      this.failures = 0;
      this.events.record(rec);
    };
    child.stdout.on("data", (d) => framer.push(d));
  }

  stop(): void {
    clearTimeout(this.retry);
    const child = this.child;
    this.child = null;
    child?.kill();
  }

  send(rec: object): void {
    this.child?.stdin?.write(`${JSON.stringify(rec)}\n`);
  }
}
