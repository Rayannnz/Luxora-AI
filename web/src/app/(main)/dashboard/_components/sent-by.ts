import { z } from "zod";

/**
 * Who sent one of the firm's own emails, and how we know. The API names a person only on proof
 * (`rules.Attribution` in the backend); this file only puts the answer into words.
 */
export const sentBySchema = z.object({
  how: z.enum(["approved", "automatic", "delegation", "own_mailbox", "unknown"]),
  /** Empty when the person is not known, or is no user of this workspace. */
  name: z.string(),
  /** The person's address. For "unknown" the address the email was sent from. */
  address: z.string(),
});

export type SentBy = z.infer<typeof sentBySchema>;

export function sentByText(by: SentBy): string {
  switch (by.how) {
    case "approved":
      return `Approved by ${by.name || by.address}, sent by Lexora`;
    case "automatic":
      return "Sent by Lexora (automatic)";
    case "delegation":
      return by.name
        ? `Sent by ${by.name} (Gmail delegation)`
        : `Sent by ${by.address} (Gmail delegation, not a user of this workspace)`;
    case "own_mailbox":
      return `Sent by ${by.name} (own mailbox)`;
    default:
      return `Sent from ${by.address} — individual sender unknown`;
  }
}
