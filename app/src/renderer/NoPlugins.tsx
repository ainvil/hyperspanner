import { setLayout } from "./panel/layout.ts";
import { createState } from "./state.ts";
import { installed } from "./store.ts";

const KEPT = "knows how to link mods";

const known = createState(localStorage.getItem(KEPT) !== null);

function keep(): void {
  localStorage.setItem(KEPT, "yes");
  known.set(true);
}

/** Tells a person without mods how to get them, until they have taken note once. */
export function NoMods() {
  const none = installed.use((mods) => mods?.length === 0);
  const told = known.use((it) => it);
  if (!none || told) return null;
  const show = () => {
    setLayout({ open: true, selected: "/mods" });
    keep();
  };
  return (
    <div className="mod-problem no-mods">
      <div className="mod-problem-head">
        <p>You have no mods. To add one, link its folder in the panel “Mods”.</p>
        <button type="button" className="button quiet" onClick={show}>
          Open “Mods”
        </button>
        <button type="button" className="button quiet" onClick={keep}>
          Not now
        </button>
      </div>
    </div>
  );
}
