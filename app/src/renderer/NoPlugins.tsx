import { setLayout } from "./panel/layout.ts";
import { createState } from "./state.ts";
import { installed } from "./store.ts";

const KEPT = "knows how to link plugins";

const known = createState(localStorage.getItem(KEPT) !== null);

function keep(): void {
  localStorage.setItem(KEPT, "yes");
  known.set(true);
}

/** Tells a person without plugins how to get them, until they have taken note once. */
export function NoPlugins() {
  const none = installed.use((plugins) => plugins?.length === 0);
  const told = known.use((it) => it);
  if (!none || told) return null;
  const show = () => {
    setLayout({ open: true, selected: "/plugins" });
    keep();
  };
  return (
    <div className="plugin-problem no-plugins">
      <div className="plugin-problem-head">
        <p>You have no plugins. To add one, link its folder in the panel “Plugins”.</p>
        <button type="button" className="button quiet" onClick={show}>
          Open “Plugins”
        </button>
        <button type="button" className="button quiet" onClick={keep}>
          Not now
        </button>
      </div>
    </div>
  );
}
