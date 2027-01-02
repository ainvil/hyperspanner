// The module `hyperspanner`: all that a plugin can import from the app. The app's own cards and commands import nothing else of it.

export { machineProblem } from "../ConnectionBar.tsx";
export { Card } from "../components/Card.tsx";
export { Code } from "../components/Code.tsx";
export { Diff, DiffCounts } from "../components/Diff.tsx";
export { Markdown } from "../components/Markdown.tsx";
export { Output, useFullOutput } from "../components/Output.tsx";
export { TerminalView } from "../components/TerminalView.tsx";
export { togglePanel } from "../panel/layout.ts";
export { openPicker } from "../session/pickers.ts";
export { SessionLink } from "../sessions/SessionLink.tsx";
export type * from "./api.ts";
export {
  addMachine,
  createMachine,
  deleteMachine,
  keepMachine,
  letReachOthers,
  listApps,
  listMachines,
  newJoinCommand,
  removeApp,
  removeMachine,
  renameMachine,
  setMachineSleepAfter,
  setSleepAfter,
  setUpSSH,
  showMachine,
  sleepAfter,
  sshSetup,
  startMachine,
  stopMachine,
  undoSSH,
  updateMachine,
  useMachines,
} from "./machines.ts";
export {
  acceptBranch,
  allowAgentPart,
  allowMachinePart,
  allowServerPart,
  answerLinkRequest,
  branchChanges,
  goBackWithPlugin,
  linkPlugin,
  // The names of version 1. The builds of old mods import them, and would not load without them.
  linkPlugin as linkMod,
  movePlugin,
  movePlugin as moveMod,
  pluginChanges,
  pluginHistory,
  pluginLog,
  publishPlugin,
  refuseBranch,
  removePlugin,
  removePlugin as removeMod,
  removeRepoRemote,
  repoRemote,
  setRepoRemote,
  syncRepoRemote,
  turnPluginOff,
  turnPluginOn,
  unlinkPlugin,
  unlinkPlugin as unlinkMod,
  usePluginRequests,
  usePlugins,
  usePlugins as useMods,
} from "./plugins.ts";
export {
  addProject,
  answerProjectRequest,
  keepProject,
  personalOutput,
  placeProject,
  projectOutput,
  setProjectUpdates,
  setUpdateTimes,
  takeProjectOff,
  updatePersonal,
  updateProject,
  updateTimes,
  useMachineSetup,
  useProjectRequests,
  useProjects,
} from "./projects.ts";
export {
  openSavedSessions,
  request,
  sendMessage,
  showToast,
  startSession,
  timelineOf,
  useSession,
  useSessionState,
  useSessions,
  useTimeline,
} from "./session.ts";
export { closeTerminal, openTerminal, useTerminals } from "./terminals.ts";
