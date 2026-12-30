// The address of a page carries only the code. Text from an address is never shown: anyone can write a link.
const PROBLEMS: Record<string, string> = {
  expired: "This took too long, was already used, or was started in another browser. Start again.",
  declined: "You did not agree to the access, so nothing was changed.",
  not_allowed: "This Google account has no access. Ask an administrator of your firm to add its address.",
  // One sentence for an unknown address, a wrong password and a locked address: it must tell a stranger nothing.
  wrong_password:
    "The email or the password is not right. After 5 wrong passwords an address is locked for 15 minutes. An administrator of your firm can give you a new password.",
  // A password that an administrator set cannot answer "Is this your firm?" for someone who uses Google here.
  confirm_with_google: "This address has signed in with Google. Sign in with Google to confirm the firm.",
  not_configured:
    "This is not set up on this installation yet. The person who runs it first puts the Google or Clio client's ID and secret into its settings: deploy/README.md says how.",
  stand_in:
    "This installation uses a stand-in for this service, so there is no account to connect. deploy/README.md says how to run it with a real one.",
  provider_unavailable: "The other service could not be reached. Nothing was changed. Try again in a moment.",
  access_not_granted: "The access was not granted in full. Connect again and leave every permission ticked.",
  wrong_account:
    "That is a different mailbox from the one this connection is for. Choose the same mailbox, or disconnect this one first.",
  already_connected: "That mailbox belongs to another connection on this page. Connect it there.",
  clio_permissions:
    "Clio refused part of what the product reads. In the Clio application's permissions, allow Tasks (read and write) and Matters, Contacts and Custom Fields (read), then connect Clio again. The server's log names what Clio refused.",
};

export function problemText(code: string | string[] | undefined): string | null {
  if (typeof code !== "string") return null;
  return Object.hasOwn(PROBLEMS, code) ? PROBLEMS[code] : "Something went wrong. Try again in a moment.";
}
