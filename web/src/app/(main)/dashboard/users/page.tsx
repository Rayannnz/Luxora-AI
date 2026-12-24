import type { Metadata } from "next";

import { getMe } from "../_components/me";
import { AddUser } from "./_components/add-user";
import { getUsers } from "./_components/data";
import { UsersTable } from "./_components/users-table";

export const metadata: Metadata = { title: "Users" };

export default async function Page() {
  const [users, me] = await Promise.all([getUsers(), getMe()]);

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-end justify-between gap-4">
        <div className="space-y-1">
          <h1 className="text-3xl tracking-tight">Users</h1>
          <p className="text-muted-foreground text-sm">
            Who can use this firm's workspace. Administrators manage connections, settings and roles. Staff see the
            daily report and the review queue.
          </p>
        </div>
        <AddUser />
      </div>
      <UsersTable users={users.map((user) => ({ ...user, isCurrentUser: user.id === me.id }))} />
    </div>
  );
}
