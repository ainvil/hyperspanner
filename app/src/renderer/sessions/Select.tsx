type Props = {
  id: string;
  label: string;
  value: string | undefined;
  onChoose: (value: string) => void;
  children: React.ReactNode;
};

/** A choice in a dialog, with its options as `children`. */
export function Select({ id, label, value, onChoose, children }: Props) {
  return (
    <div className="select">
      <label htmlFor={id}>{label}</label>
      <select id={id} className="input" value={value} onChange={(e) => onChoose(e.target.value)}>
        {children}
      </select>
    </div>
  );
}
