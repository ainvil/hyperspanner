import { addFunction, type Program } from "hyperspanner/program";
import { readSecret } from "./openbao.ts";

const SECRET = "secret/data/plugins";

export type Check = { secret: string; problem: string | null; checked: string };

// The answer goes to the app, so it says only whether it worked, and nothing of the secret.
async function check(): Promise<Check> {
  const done = (problem: string | null) => ({ secret: SECRET, problem, checked: new Date().toISOString() });
  try {
    await readSecret(SECRET);
    return done(null);
  } catch (error) {
    return done((error as Error).message);
  }
}

export default (() => addFunction("check", check)) satisfies Program;
