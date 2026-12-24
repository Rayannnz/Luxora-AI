"use client";

import { useOptimistic } from "react";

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
      <div className="text-right">{!row.original.isCurrentUser && <RemoveButton user={row.original} />}</div>
    ),
  },
];

const getRowId = (user: UserRow) => user.id;
const searchText = (user: UserRow) => [user.name, user.email, ROLE_LABELS[user.role]].join(" ");

export function UsersTable({ users }: { users: UserRow[] }) {
  return (
    <DataTable
      columns={columns}
      data={users}
      getRowId={getRowId}
      searchText={searchText}
      searchPlaceholder="Search users…"
      emptyMessage="No users."
    />
  );
}
