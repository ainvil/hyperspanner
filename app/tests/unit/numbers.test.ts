import { expect, test } from "vitest";
import { costText, percentText, tokensText } from "../../src/renderer/session/numbers.ts";

test("numbers keep the digits that a run changes, also where rounding adds a digit", () => {
  expect([950, 84_213, 200_000, 999_700, 1_048_576].map(tokensText)).toEqual(["950", "84.2K", "200K", "1M", "1.05M"]);
  expect([0, 0.62, 9.94, 9.96, 42.4, 100].map(percentText)).toEqual(["0.0%", "0.6%", "9.9%", "10%", "42%", "100%"]);
  expect([0, 0.0123, 0.9994, 0.9996, 12.345].map(costText)).toEqual(["$0.000", "$0.012", "$0.999", "$1.00", "$12.35"]);
});
