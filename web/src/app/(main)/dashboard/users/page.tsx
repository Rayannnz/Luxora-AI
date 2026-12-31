import type { Metadata } from "next";

import { getMailboxes } from "../_components/mailbox";
import { getMe } from "../_components/me";
import { AddUser } from "./_components/add-user";
import { getUsers } from "./_components/data";
import { UsersTable } from "./_components/users-table";

export const metadata: Metadata = { title: "Users" };

export default async function Page() {
  const [users, me, mailboxes] = await Promise.all([getUsers(), getMe(), getMailboxes()]);
  // With one mailbox there is nothing to choose between, unless somebody is limited already.
  const choices =
    mailboxes.length > 1 || users.some((user) => !user.allMailboxes)
      ? mailboxes.map(({ id, name }) => ({ id, name }))
      : undefined;

  return (
    <div className="flex flex-1 flex-col gap-4">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div className="space-y-1">
          <h1 className="text-3xl font-semibold tracking-tight">Users</h1>
          <p className="text-muted-foreground text-sm">
            Who can use this firm's workspace. Administrators manage connections, settings and roles. Staff see the
            daily report and the review queue, of every mailbox or of the mailboxes chosen for them here.
          </p>
        </div>
        <AddUser />
      </div>
      <UsersTable users={users.map((user) => ({ ...user, isCurrentUser: user.id === me.id }))} mailboxes={choices} />
    </div>
  );
}
