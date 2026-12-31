import { Select } from "@base-ui/react/select";
import { report } from "../store.ts";
import { composerField } from "./composerField.ts";
import { usePicker } from "./pickers.ts";

type Props = { session: string; level: string; levels: string[] };

export function ThinkingPicker({ session, level, levels }: Props) {
  const [open, setOpen] = usePicker("thinking");
  const choose = (level: string | null) => {
    if (level) window.hyperspanner.hostOp(session, "set_thinking", { level }).catch(report);
  };
  return (
    <Select.Root value={level} onValueChange={choose} open={open} onOpenChange={setOpen}>
      <Select.Trigger className="button quiet picker" aria-label={`Thinking level: ${level}`}>
        <span className="picker-label">Thinking</span> {level}
      </Select.Trigger>
      <Select.Portal>
        <Select.Positioner className="picker-at" side="top" align="start" sideOffset={6} alignItemWithTrigger={false}>
          <Select.Popup className="popup" finalFocus={composerField}>
            <Select.List>
              {levels.map((l) => (
                <Select.Item key={l} value={l} className="popup-item picker-item">
                  <Select.ItemText>{l}</Select.ItemText>
                </Select.Item>
              ))}
            </Select.List>
          </Select.Popup>
        </Select.Positioner>
      </Select.Portal>
    </Select.Root>
  );
}
