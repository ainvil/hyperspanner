import { Combobox } from "@base-ui/react/combobox";
import { useEffect, useState } from "react";
import type { ClientState } from "../../shared/api.ts";
import { report } from "../store.ts";
import { composerField } from "./composerField.ts";
import { usePicker } from "./pickers.ts";

/** One of the models that the host lists. `enabled`: a favourite in pi's settings. */
type Model = { provider: string; id: string; name: string; enabled: boolean };
type Group = { value: string; items: Model[] };

type Props = { session: string; model: ClientState["model"] };

export function ModelPicker({ session, model }: Props) {
  const [open, setOpen] = usePicker("model");
  const [models, setModels] = useState<Model[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setError(null);
    window.hyperspanner
      .hostOp(session, "models")
      .then((result) => setModels((result as { models: Model[] }).models))
      .catch((e: Error) => setError(e.message));
  }, [open, session]);
  const choose = (m: Model | null) => {
    if (!m) return;
    window.hyperspanner.hostOp(session, "set_model", { provider: m.provider, modelId: m.id }).catch(report);
  };

  return (
    <Combobox.Root
      items={groups(models ?? [])}
      value={models?.find((m) => m.id === model?.id && m.provider === model.provider) ?? null}
      onValueChange={choose}
      open={open}
      onOpenChange={setOpen}
      itemToStringLabel={(m: Model) => m.name}
      filter={matches}
      autoHighlight
    >
      <Combobox.Trigger className="button quiet picker" aria-label={`Model: ${model?.name ?? "none"}`}>
        {model?.name ?? "Choose a model"}
      </Combobox.Trigger>
      <Combobox.Portal>
        <Combobox.Positioner className="picker-at" side="top" align="start" sideOffset={6}>
          <Combobox.Popup className="popup model-popup" aria-label="Models" finalFocus={composerField}>
            <Combobox.Input className="input" placeholder="Search models" aria-label="Search models" />
            {error ? (
              <p className="error model-note">{error}</p>
            ) : (
              <Combobox.Empty className="model-empty">
                {!models
                  ? "Asking pi for its models."
                  : models.length
                    ? "No model matches."
                    : "Pi has no model. Sign in to a provider: run pi in a terminal, and then /reload in the chat."}
              </Combobox.Empty>
            )}
            <Combobox.List className="model-list">
              {(group: Group) => (
                <Combobox.Group key={group.value} items={group.items}>
                  <Combobox.GroupLabel className="model-group">{group.value}</Combobox.GroupLabel>
                  <Combobox.Collection>
                    {(m: Model) => (
                      <Combobox.Item
                        key={`${m.provider}/${m.id}`}
                        value={m}
                        className="popup-item picker-item"
                        title={m.id}
                      >
                        {m.name}
                        <span className="model-provider">{m.provider}</span>
                      </Combobox.Item>
                    )}
                  </Combobox.Collection>
                </Combobox.Group>
              )}
            </Combobox.List>
          </Combobox.Popup>
        </Combobox.Positioner>
      </Combobox.Portal>
    </Combobox.Root>
  );
}

function groups(models: Model[]): Group[] {
  const favourites = models.filter((m) => m.enabled);
  const others = models.filter((m) => !m.enabled);
  return [
    { value: "Favourites", items: favourites },
    { value: favourites.length ? "Other models" : "Models", items: others },
  ].filter((g) => g.items.length);
}

/** Each word of the query is in the model's name, ID or provider. */
function matches(m: Model, query: string): boolean {
  const text = `${m.name} ${m.id} ${m.provider}`.toLowerCase();
  return query
    .toLowerCase()
    .split(/\s+/)
    .every((word) => text.includes(word));
}
