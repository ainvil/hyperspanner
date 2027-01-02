type TimeProps = {
  label: string;
  value: number | "never" | null;
  /** What the person can choose from, and how it reads. */
  times: (number | "never")[];
  text(time: number | "never"): string;
  /** What null follows, if the person can choose that. */
  usual?: { of: string; time: number | "never" };
  onChoose(time: number | "never" | null): void;
};

/** The person chooses when something happens by itself, or that it does not. */
export function TimeSelect({ label, value, times, text, usual, onChoose }: TimeProps) {
  const all = value === null || times.includes(value) ? times : [value, ...times];
  return (
    <label className="machines-sleep">
      {label}
      <select
        value={String(value)}
        onChange={(e) => {
          const { value } = e.target;
          onChoose(value === "null" ? null : value === "never" ? value : Number(value));
        }}
      >
        {usual && (
          <option value="null">
            as {usual.of}: {text(usual.time)}
          </option>
        )}
        {all.map((time) => (
          <option key={time} value={time}>
            {text(time)}
          </option>
        ))}
      </select>
    </label>
  );
}
