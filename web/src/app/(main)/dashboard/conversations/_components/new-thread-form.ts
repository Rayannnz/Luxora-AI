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

/** Limits of the files on one email. The API holds the same ones (`backend/internal/api/files.go`). */
const MAX_FILES = 10;
const MAX_FILE_BYTES = 20 * 1024 * 1024;

/** The form in the window: what is sent as values, and the files, which go beside them. */
export const newThreadDialogSchema = newThreadFormSchema.extend({
  files: z
    .array(z.file())
    .max(MAX_FILES, "Attach at most 10 files. Remove some and try again.")
    .refine(
      (files) => files.reduce((sum, file) => sum + file.size, 0) <= MAX_FILE_BYTES,
      "The files may be 20 MB in all. Remove some and try again.",
    ),
});

export type NewThreadDialogValues = z.infer<typeof newThreadDialogSchema>;

/** Tells one chosen file from another: choosing the same file twice attaches it once. */
export const fileKey = (file: File) => `${file.name}/${file.size}/${file.lastModified}`;

export function addFiles(chosen: File[], added: File[]): File[] {
  return [...new Map([...chosen, ...added].map((file) => [fileKey(file), file])).values()];
}

/** A file's size as a person reads it. */
export function fileSize(bytes: number): string {
  if (bytes < 1024) return bytes === 1 ? "1 byte" : `${bytes} bytes`;
  if (bytes < 1024 * 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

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
