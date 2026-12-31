// The OS the host acts for: process.platform, or HYPERSPANNER_PLATFORM when set. The tests set it to run the Linux way of
// shrinking images on any machine, with stand-in tools on PATH.
export const IS_MAC = (process.env.HYPERSPANNER_PLATFORM || process.platform) === "darwin";
