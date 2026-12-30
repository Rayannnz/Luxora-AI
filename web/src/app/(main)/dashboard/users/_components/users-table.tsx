"use client";

import { useMemo, useOptimistic } from "react";

import type { ColumnDef } from "@tanstack/react-table";

import { DataTable } from "@/components/data-table";
import { DateTime } from "@/components/date-time";
import { Avatar, AvatarFallback } from "@/components/ui/avatar";
import { NativeSelect, NativeSelectOption } from "@/components/ui/native-select";
import type { DataTableFeatures } from "@/lib/data-table-features";
import { getInitials } from "@/lib/utils";

import { ConfirmButton } from "../../_components/confirm-button";
import { useAction } from "../../_components/use-action";
import { changeRole, removeUser } from "./actions";
import type { AppUser, UserRole } from "./data";
import { type MailboxChoice, MailboxesDialog } from "./mailboxes-dialog";
import { PasswordDialog } from "./password-dialog";
import { ROLE_LABELS } from "./roles";

type UserRow = AppUser & { isCurrentUser: boolean };

function RoleSelect({ user }: { user: UserRow }) {
  const { pending, run } = useAction();
  // Shows the chosen role while it is being saved, then whatever the API says it is.
  const [role, setRole] = useOptimistic(user.role);

  const onChange = (next: UserRole) =>
    run(() => changeRole(user.id, next), `Changed ${user.name} to ${ROLE_LABELS[next]}`, {
      onStart: () => setRole(next),
    });

  return (
    <NativeSelect
      size="sm"
      className="min-w-34"
      aria-label={`Role of ${user.name}`}
      value={role}
      // Nobody removes their own administrator role by accident.
      disabled={user.isCurrentUser || pending}
      title={user.isCurrentUser ? "You cannot change your own role." : undefined}
      onChange={(event) => onChange(event.target.value as UserRole)}
    >
      {Object.entries(ROLE_LABELS).map(([value, label]) => (
        <NativeSelectOption key={value} value={value}>
          {label}
        </NativeSelectOption>
      ))}
    </NativeSelect>
  );
}

function RemoveButton({ user }: { user: UserRow }) {
  const { pending, run } = useAction();

  return (
    <ConfirmButton
      variant="outline"
      size="sm"
      disabled={pending}
      title={`Remove ${user.name}?`}
      description="They are signed out at once and can no longer sign in. What they decided stays in the audit log."
      confirmLabel="Remove"
      onConfirm={() => run(() => removeUser(user.id), `Removed ${user.name}`)}
    >
      Remove
    </ConfirmButton>
  );
}

const columns: ColumnDef<DataTableFeatures, UserRow>[] = [
  {
    accessorKey: "name",
    header: "Name",
    cell: ({ row }) => (
      <div className="flex items-center gap-3">
        <Avatar className="size-8 rounded-lg">
          <AvatarFallback className="rounded-lg">{getInitials(row.original.name)}</AvatarFallback>
        </Avatar>
        <div className="flex min-w-0 flex-col">
          <span className="font-medium">{row.original.name}</span>
          <span className="text-muted-foreground text-sm">{row.original.email}</span>
        </div>
      </div>
    ),
  },
  {
    accessorKey: "role",
    header: "Role",
    cell: ({ row }) => <RoleSelect user={row.original} />,
  },
  {
    id: "lastSignInAt",
    accessorFn: (user) => user.lastSignInAt ?? "",
    header: "Last sign-in",
    cell: ({ row }) =>
      row.original.lastSignInAt ? (
        <DateTime iso={row.original.lastSignInAt} />
      ) : (
        <span className="text-muted-foreground">Never</span>
      ),
  },
  {
    id: "remove",
    header: () => <span className="sr-only">Actions</span>,
    enableSorting: false,
    // Nobody removes themselves.
    cell: ({ row }) => (
      <div className="flex justify-end gap-2">
        <PasswordDialog user={row.original} />
        {!row.original.isCurrentUser && <RemoveButton user={row.original} />}
      </div>
    ),
  },
];

/** What the Mailboxes column says of a person. An administrator always sees every mailbox. */
const seen = (user: UserRow, mailboxes: MailboxChoice[]) => {
  if (user.allMailboxes || user.role === "administrator") return "All mailboxes";
  const names = mailboxes.filter(({ id }) => user.mailboxes.includes(id)).map(({ name }) => name);
  return names.length > 0 ? names.join(", ") : "No mailbox";
};

/** Whose work each person sees, and for staff the dialog that changes it. */
const mailboxesColumn = (mailboxes: MailboxChoice[]): ColumnDef<DataTableFeatures, UserRow> => ({
  id: "mailboxes",
  accessorFn: (user) => seen(user, mailboxes),
  header: "Mailboxes",
  enableSorting: false,
  cell: ({ row, getValue }) => (
    <div className="flex items-center gap-3">
      <span>{getValue<string>()}</span>
      {row.original.role === "staff" && <MailboxesDialog user={row.original} mailboxes={mailboxes} />}
    </div>
  ),
});

const getRowId = (user: UserRow) => user.id;
const searchText = (user: UserRow) => [user.name, user.email, ROLE_LABELS[user.role]].join(" ");

export function UsersTable({
  users,
  mailboxes,
}: {
  users: UserRow[];
  /** Given when there are mailboxes to choose between: the table then says whose work each person sees. */
  mailboxes?: MailboxChoice[];
}) {
  // After the role, before the last sign-in.
  const shown = useMemo(
    () => (mailboxes ? [...columns.slice(0, 2), mailboxesColumn(mailboxes), ...columns.slice(2)] : columns),
    [mailboxes],
  );

  return (
    <DataTable
      columns={shown}
      data={users}
      getRowId={getRowId}
      searchText={searchText}
      searchPlaceholder="Search users…"
      emptyMessage="No users."
    />
  );
}
