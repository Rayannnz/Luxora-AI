// An email usually repeats the whole conversation below what its sender wrote. On the review
// screen that buried the one message a person had to read under pages of old ones (seen with
// a real mailbox, 28 December 2026). splitQuoted finds where the repeated part begins.
//
// ponytail: it goes by the lines mail programs write ("On ... wrote:", ">", Outlook's header
// block). A program that quotes without any of them shows in full, as before.
export function splitQuoted(body: string): { text: string; quoted: string } {
  const lines = body.split("\n");
  const start = lines.findIndex((raw, i) => {
    const line = raw.trim();
    const next = (lines[i + 1] ?? "").trim();
    return (
      line.startsWith(">") ||
      /^-{2,}\s*(Original|Forwarded) Message\s*-{2,}$/i.test(line) ||
      /^_{10,}$/.test(line) ||
      /^On .{5,200}wrote:$/.test(line) ||
      (/^On .{5,200}$/.test(line) && /wrote:$/.test(next)) ||
      (/^From:\s*\S/.test(line) && lines.slice(i + 1, i + 5).some((l) => /^(Sent|Date):\s*\S/.test(l.trim())))
    );
  });
  const text = start > 0 ? lines.slice(0, start).join("\n").trimEnd() : "";
  // A message that is nothing but a quotation is shown as it is.
  if (text.trim() === "") return { text: body, quoted: "" };
  return { text, quoted: lines.slice(start).join("\n").trim() };
}
