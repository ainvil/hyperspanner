import { AlertDialog } from "@base-ui/react/alert-dialog";
import { Menu } from "@base-ui/react/menu";
import { useState } from "react";
import type { Session, SessionOp } from "../../shared/api.ts";
import { sessionTitle } from "../sessions/names.ts";
import { report } from "../store.ts";

export function SessionMenu({ session }: { session: Session }) {
  const [removing, setRemoving] = useState(false);
  const run = (op: SessionOp) => window.hyperspanner.sessionOp(op, session.id).catch(report);
  return (
    <>
      <Menu.Root>
        <Menu.Trigger className="button quiet" aria-label="Session menu">
          ⋯
        </Menu.Trigger>
        <Menu.Portal>
          <Menu.Positioner align="end" sideOffset={4}>
            <Menu.Popup className="popup">
              {session.running ? (
                <Menu.Item className="popup-item" onClick={() => run("close")}>
                  Close
                </Menu.Item>
              ) : (
                <Menu.Item className="popup-item" onClick={() => run("open")}>
                  Open
                </Menu.Item>
              )}
              <Menu.Item className="popup-item" onClick={() => setRemoving(true)}>
                Remove…
              </Menu.Item>
            </Menu.Popup>
          </Menu.Positioner>
        </Menu.Portal>
      </Menu.Root>
      <AlertDialog.Root open={removing} onOpenChange={setRemoving}>
        <AlertDialog.Portal>
          <AlertDialog.Backdrop className="backdrop" />
          <AlertDialog.Popup className="dialog">
            <AlertDialog.Title className="dialog-title">Remove “{sessionTitle(session)}”?</AlertDialog.Title>
            <AlertDialog.Description>
              This stops the session and takes it off the list. Pi keeps its own file of the conversation.
            </AlertDialog.Description>
            <div className="dialog-buttons">
              <AlertDialog.Close className="button">Cancel</AlertDialog.Close>
              <AlertDialog.Close className="button danger" onClick={() => run("remove")}>
                Remove
              </AlertDialog.Close>
            </div>
          </AlertDialog.Popup>
        </AlertDialog.Portal>
      </AlertDialog.Root>
    </>
  );
}
