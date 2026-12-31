// Lets a command open a picker of the status line.

import { useEffect, useState } from "react";

type Picker = "model" | "thinking";

/** The pickers on screen. */
const openers = new Map<Picker, () => void>();

/** Whether the picker is open, and the function that changes it. */
export function usePicker(picker: Picker): [boolean, (open: boolean) => void] {
  const [open, setOpen] = useState(false);
  useEffect(() => {
    openers.set(picker, () => setOpen(true));
    return () => void openers.delete(picker);
  }, [picker]);
  return [open, setOpen];
}

/** Opens a picker below the text box. Returns false if the picker is not on screen, as when the model has no thinking levels. */
export function openPicker(picker: Picker): boolean {
  const open = openers.get(picker);
  open?.();
  return !!open;
}
