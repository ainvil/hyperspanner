import { contextBridge, ipcRenderer } from "electron";
import type { Api } from "../shared/api.ts";

const call =
  (name: string) =>
  async (...args: unknown[]) => {
    try {
      return await ipcRenderer.invoke(name, ...args);
    } catch (e) {
      // Electron puts "Error invoking remote method '…': Error: " before the text, which is for the person.
      throw new Error((e as Error).message.replace(/^Error invoking remote method '\w+': (Error: )?/, ""));
    }
  };

const api = {
  onEvent: (listener) => {
    ipcRenderer.on("event", (_event, event) => listener(event));
  },
  signIn: call("signIn"),
  endSignIn: call("endSignIn"),
  ready: call("ready"),
  select: call("select"),
  use: call("use"),
  resync: call("resync"),
  startSession: call("startSession"),
  sessionOp: call("sessionOp"),
  archiveSession: call("archiveSession"),
  archivedSessions: call("archivedSessions"),
  deleteArchivedSession: call("deleteArchivedSession"),
  setGuard: call("setGuard"),
  savedSessions: call("savedSessions"),
  closeSavedSessions: call("closeSavedSessions"),
  openTerminal: call("openTerminal"),
  closeTerminal: call("closeTerminal"),
  showTerminal: call("showTerminal"),
  toTerminal: call("toTerminal"),
  openTerminalLink: call("openTerminalLink"),
  hostOp: call("hostOp"),
  send: call("send"),
  sendAgain: call("sendAgain"),
  discard: call("discard"),
  listMachines: call("listMachines"),
  sshSetup: call("sshSetup"),
  setUpSSH: call("setUpSSH"),
  undoSSH: call("undoSSH"),
  addMachine: call("addMachine"),
  renameMachine: call("renameMachine"),
  newJoinCommand: call("newJoinCommand"),
  letReachOthers: call("letReachOthers"),
  updateMachine: call("updateMachine"),
  removeMachine: call("removeMachine"),
  createMachine: call("createMachine"),
  startMachine: call("startMachine"),
  stopMachine: call("stopMachine"),
  deleteMachine: call("deleteMachine"),
  keepMachine: call("keepMachine"),
  sleepAfter: call("sleepAfter"),
  setSleepAfter: call("setSleepAfter"),
  setMachineSleepAfter: call("setMachineSleepAfter"),
  deletedMachines: call("deletedMachines"),
  listApps: call("listApps"),
  removeApp: call("removeApp"),
  linkPlugin: call("linkPlugin"),
  movePlugin: call("movePlugin"),
  unlinkPlugin: call("unlinkPlugin"),
  allowServerPart: call("allowServerPart"),
  pluginLog: call("pluginLog"),
  pluginHistory: call("pluginHistory"),
  pluginChanges: call("pluginChanges"),
  publishPlugin: call("publishPlugin"),
  goBackWithPlugin: call("goBackWithPlugin"),
  branchChanges: call("branchChanges"),
  acceptBranch: call("acceptBranch"),
  refuseBranch: call("refuseBranch"),
  answerLinkRequest: call("answerLinkRequest"),
  repoRemote: call("repoRemote"),
  setRepoRemote: call("setRepoRemote"),
  removeRepoRemote: call("removeRepoRemote"),
  syncRepoRemote: call("syncRepoRemote"),
  turnPluginOff: call("turnPluginOff"),
  turnPluginOn: call("turnPluginOn"),
  callServerPart: call("callServerPart"),
  allowMachinePart: call("allowMachinePart"),
  allowAgentPart: call("allowAgentPart"),
  callMachinePart: call("callMachinePart"),
  removePlugin: call("removePlugin"),
  addProject: call("addProject"),
  placeProject: call("placeProject"),
  takeProjectOff: call("takeProjectOff"),
  keepProject: call("keepProject"),
  updateProject: call("updateProject"),
  updatePersonal: call("updatePersonal"),
  updateTimes: call("updateTimes"),
  setUpdateTimes: call("setUpdateTimes"),
  setProjectUpdates: call("setProjectUpdates"),
  projectOutput: call("projectOutput"),
  personalOutput: call("personalOutput"),
  pluginStartsSession: call("pluginStartsSession"),
  pluginReadsSession: call("pluginReadsSession"),
  pluginSendsMessage: call("pluginSendsMessage"),
  pluginEndsSession: call("pluginEndsSession"),
} as Api;

contextBridge.exposeInMainWorld("hyperspanner", api);
