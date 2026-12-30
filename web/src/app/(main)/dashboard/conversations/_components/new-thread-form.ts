// The form for one new conversation with people of a matter's conversations (PRD FR-17). The API checks
// everything again, and takes only people who are in the chosen conversations.
import { z } from "zod";

export const newThreadFormSchema = z.object({
  to: z.array(z.string()).min(1, "Choose at least one person to write to.").max(20, "Choose at most 20 people."),
  mailboxId: z.string().min(1, "Choose the mailbox to write from."),
  subject: z
    .string()
    .trim()
    .min(1, "Enter a subject.")
    .max(200, "Use one line of at most 200 characters.")
    .refine((subject) => !/[\r\n]/.test(subject), "Use one line of at most 200 characters."),
  text: z.string().trim().min(1, "Enter the text of the email.").max(4000, "Use at most 4000 characters."),
});

export type NewThreadValues = z.infer<typeof newThreadFormSchema>;

/** A person outside the firm in a conversation, as Clio names them. */
export interface Person {
  email: string;
  name: string;
  /** Empty when the address is no contact of this matter. */
  role: string;
}

/** The people outside the firm in these conversations, each once, in the order they are met. */
export function peopleOf(conversations: { people: Person[] }[]): Person[] {
  const seen = new Map<string, Person>();
  for (const conversation of conversations) {
    for (const person of conversation.people) {
      if (!seen.has(person.email)) seen.set(person.email, person);
    }
  }
  return [...seen.values()];
}

/**
 * True when the chosen people were never all in one conversation together. One email to all of them then shows
 * each of them who the others are, which a law firm may not want.
 */
export function neverTogether(conversations: { people: Person[] }[], chosen: string[]): boolean {
  if (chosen.length < 2) return false;
  return !conversations.some((conversation) =>
    chosen.every((email) => conversation.people.some((person) => person.email === email)),
  );
}
