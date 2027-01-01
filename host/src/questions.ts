// The questions that outlive the program that asked them (protocol.md "Questions after a restart"): the host keeps those
// of a run when Pi or the host ends, and sends the person's answer to Pi as a message.

import type { Dialog } from "./chat.ts";

/** The `answer` is the person's, and waits for that of the other questions or is on its way to Pi. Null: they skipped the question. */
export type Question = Dialog & { answer?: string | null };

/** Such a question no longer times out, since nobody would go on without an answer. */
export const withoutTimeout = ({ timeoutAt, ...q }: Question): Question => q;

/**
 * A choice with this text lets the person type an answer, as in extension/ask-user/pi-chat-ask-user.ts. The program that
 * would have asked for it is gone, so the host asks.
 */
export const OTHER = "Other…";

/** What Pi gets. It no longer has the question, and its model would only see that the tool gave no result. */
export function answerMessage(questions: Question[]): string {
  const many = questions.length > 1;
  const asked = questions.map(({ title, message, answer }) =>
    [
      `Question: ${title}`,
      ...(message ? [message] : []),
      answer ? `Answer: ${answer}` : "I skipped this question. Do not assume an answer.",
    ].join("\n"),
  );
  return [
    `The chat was interrupted before you got my ${many ? "answers to these questions" : "answer to this question"}. Do not ask again.`,
    ...asked,
    `Go on from there. Anything that waited for ${many ? "these answers" : "this answer"} has not run.`,
  ].join("\n\n");
}
