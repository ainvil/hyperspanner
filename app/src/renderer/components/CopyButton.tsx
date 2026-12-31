import { useEffect, useState } from "react";
import { report } from "../store.ts";

/** Shows while the pointer is on the block that it copies. */
export function CopyButton({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);
  const copy = () => navigator.clipboard.writeText(text).then(() => setCopied(true), report);
  return (
    <button type="button" className="copy" data-copied={copied || undefined} onClick={() => void copy()}>
      {copied ? "Copied" : "Copy"}
    </button>
  );
}
