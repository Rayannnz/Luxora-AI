"use client";

import { useState } from "react";

import { zodResolver } from "@hookform/resolvers/zod";
import { Pencil, Plus, Search, Users } from "lucide-react";
import { useForm } from "react-hook-form";

import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Spinner } from "@/components/ui/spinner";
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

import { FormField } from "../../settings/_components/form-field";
import { useSave } from "../../settings/_components/use-save";
import { ConfirmButton } from "../confirm-button";
import { useAction } from "../use-action";
import { addFromClio, addLeadSource, removeContact, saveContact, searchClio, searchContacts } from "./actions";
import { CONTACT_LISTS, type ContactKind } from "./categories";
import type { ClioContact, ClioContacts, Contact, ContactList } from "./data";
import { type ContactValues, contactSchema } from "./schema";

const EMPTY: ContactValues = { name: "", email: "" };

/** The form of a lead source, the one kind of contact that is typed in: a new one, or an existing one to change. */
function LeadDialog({ contact }: { contact?: Contact }) {
  const words = CONTACT_LISTS.lead;
  const start: ContactValues = contact ? { name: contact.name, email: contact.email } : EMPTY;
  const [open, setOpen] = useState(false);
  const form = useForm<ContactValues>({ resolver: zodResolver(contactSchema), defaultValues: start });
  const { pending, save } = useSave(form);

  const onOpenChange = (next: boolean) => {
    setOpen(next);
    form.reset(start);
  };

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogTrigger asChild>
        {contact ? (
          <Button variant="outline" size="sm" aria-label={`Edit ${contact.name}`}>
            <Pencil data-icon="inline-start" />
            Edit
          </Button>
        ) : (
          <Button size="sm">
            <Plus data-icon="inline-start" />
            {words.add}
          </Button>
        )}
      </DialogTrigger>
      <DialogContent>
        <form
          noValidate
          className="flex flex-col gap-4"
          onSubmit={form.handleSubmit((values) =>
            save(
              () => (contact ? saveContact(contact.id, values) : addLeadSource(values)),
              contact ? `Saved ${values.name}` : `Added ${values.name}`,
              () => onOpenChange(false),
            ),
          )}
        >
          <DialogHeader>
            <DialogTitle>{contact ? `Edit ${words.one}` : words.add}</DialogTitle>
            <DialogDescription>
              Email from this address is listed on this screen while it is unread and unanswered. No email is sent to
              anyone.
            </DialogDescription>
          </DialogHeader>
          <FormField
            control={form.control}
            name="name"
            label="Name"
            render={(field, props) => <Input {...field} {...props} autoComplete="off" />}
          />
          <FormField
            control={form.control}
            name="email"
            label="Email address"
            render={(field, props) => <Input {...field} {...props} type="email" autoComplete="off" />}
          />
          <DialogFooter>
            <Button type="submit" disabled={pending}>
              {contact ? "Save" : words.add}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

/** What a search is at: asking, or answered with what it found or with the reason it could not be done. */
type Asked<T> = { searching: boolean; found?: T; problem?: string };

/** A search field with its button. Clio and the list are asked when a person asks, not at every letter. */
function SearchForm({
  label,
  text,
  onText,
  onSearch,
  searching,
}: {
  label: string;
  text: string;
  onText: (text: string) => void;
  onSearch: () => void;
  searching: boolean;
}) {
  return (
    <form
      className="flex gap-2"
      onSubmit={(event) => {
        event.preventDefault();
        onSearch();
      }}
    >
      <Input
        type="search"
        aria-label={label}
        placeholder={label}
        value={text}
        maxLength={100}
        onChange={(event) => onText(event.target.value)}
      />
      <Button type="submit" variant="outline" disabled={searching}>
        <Search data-icon="inline-start" />
        Search
      </Button>
    </form>
  );
}

/**
 * The window that takes a contact from Clio's address book onto a list. Nobody types a name or an address here: both
 * are Clio's. Clio is asked when the window opens and at each search.
 */
function ClioPicker({ kind }: { kind: ContactKind }) {
  const words = CONTACT_LISTS[kind];
  const [text, setText] = useState("");
  const [asked, setAsked] = useState<Asked<ClioContacts>>({ searching: false });
  const { pending, run } = useAction();

  const search = async (query: string) => {
    setAsked((current) => ({ ...current, searching: true, problem: undefined }));
    const result = await searchClio(kind, query).catch(() => ({
      ok: false as const,
      message: "The server could not be reached. Reload the page and try again.",
    }));
    setAsked(result.ok ? { searching: false, found: result.found } : { searching: false, problem: result.message });
  };
  const add = (contact: ClioContact) =>
    run(() => addFromClio(kind, contact.clioId), `Added ${contact.name}`, {
      onResult: (result) => {
        // On the list now, so Clio would no longer offer it.
        if (result.ok) {
          setAsked((current) => ({
            ...current,
            found: current.found && {
              ...current.found,
              contacts: current.found.contacts.filter((other) => other.clioId !== contact.clioId),
            },
          }));
        }
      },
    });

  return (
    <Dialog
      onOpenChange={(open) => {
        if (!open) return;
        setText("");
        void search("");
      }}
    >
      <DialogTrigger asChild>
        <Button size="sm">
          <Plus data-icon="inline-start" />
          {words.add}
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{words.add}</DialogTitle>
          <DialogDescription>{words.fromClio}</DialogDescription>
        </DialogHeader>
        <SearchForm
          label="Search Clio by name or email address"
          text={text}
          onText={setText}
          onSearch={() => void search(text)}
          searching={asked.searching}
        />
        <div aria-live="polite" className="flex min-h-24 flex-col gap-2">
          {asked.searching && (
            <p className="text-muted-foreground flex items-center gap-2 text-sm">
              <Spinner /> Asking Clio…
            </p>
          )}
          {asked.problem && (
            <p role="alert" className="text-destructive text-sm">
              {asked.problem}
            </p>
          )}
          {!asked.searching && asked.found?.contacts.length === 0 && (
            <p className="text-muted-foreground text-sm">
              Clio has no contact with an email address that matches and is not on this list already.
            </p>
          )}
          {asked.found && asked.found.contacts.length > 0 && (
            <ul aria-label="Contacts in Clio" className="max-h-[50vh] divide-y overflow-y-auto rounded-lg border">
              {asked.found.contacts.map((contact) => (
                <li key={contact.clioId} className="flex items-center gap-3 px-4 py-3">
                  <div className="min-w-0 flex-1">
                    <p className="text-sm font-medium">
                      {contact.name || "No name in Clio"}
                      {contact.isClient && <span className="text-muted-foreground font-normal"> · Client</span>}
                    </p>
                    <p className="text-muted-foreground text-sm break-all">{contact.emails.join(", ")}</p>
                  </div>
                  <Button
                    variant="outline"
                    size="sm"
                    disabled={pending}
                    aria-label={`Add ${contact.name}`}
                    onClick={() => add(contact)}
                  >
                    Add
                  </Button>
                </li>
              ))}
            </ul>
          )}
          {asked.found?.more && (
            <p className="text-muted-foreground text-sm">Clio has more contacts that match. Search for a name.</p>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}

function RemoveButton({ contact }: { contact: Contact }) {
  const { pending, run } = useAction();

  return (
    <ConfirmButton
      variant="outline"
      size="sm"
      disabled={pending}
      title={`Remove ${contact.name}?`}
      description={
        contact.fromClio
          ? "The contact leaves this list with every address Clio has for it. Email from it is then no longer listed here. Nothing changes in Clio or in Gmail."
          : "Email from this address is then no longer listed here. Nothing changes in Gmail."
      }
      confirmLabel="Remove"
      onConfirm={() => run(() => removeContact(contact.id), `Removed ${contact.name}`)}
    >
      Remove
    </ConfirmButton>
  );
}

/** What a person can do about one row: change and remove what was typed, remove what staff took from Clio. */
function RowActions({ contact }: { contact: Contact }) {
  if (contact.automatic) {
    return <span className="text-muted-foreground text-sm">Client in Clio</span>;
  }
  return (
    <div className="flex justify-end gap-2">
      {!contact.fromClio && <LeadDialog contact={contact} />}
      <RemoveButton contact={contact} />
    </div>
  );
}

/** The window with the list: the first hundred by name, and a search for a list that holds more. */
function ListWindow({ kind, list }: { kind: ContactKind; list: ContactList }) {
  const words = CONTACT_LISTS[kind];
  const [text, setText] = useState("");
  const [asked, setAsked] = useState<Asked<ContactList>>({ searching: false });
  // What the page read is the list until a person searches. It is read again with the page, a search is not.
  const shown = asked.found ?? list;

  const search = async () => {
    if (text.trim() === "") {
      setAsked({ searching: false });
      return;
    }
    setAsked((current) => ({ ...current, searching: true, problem: undefined }));
    const result = await searchContacts(kind, text).catch(() => ({
      ok: false as const,
      message: "The server could not be reached. Reload the page and try again.",
    }));
    setAsked(result.ok ? { searching: false, found: result.found } : { searching: false, problem: result.message });
  };

  return (
    <Dialog
      onOpenChange={(open) => {
        if (open) return;
        setText("");
        setAsked({ searching: false });
      }}
    >
      <DialogTrigger asChild>
        <Button variant="outline" size="sm">
          <Users data-icon="inline-start" />
          {words.title} ({list.total})
        </Button>
      </DialogTrigger>
      <DialogContent className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{words.title}</DialogTitle>
          <DialogDescription>{words.about}</DialogDescription>
        </DialogHeader>
        {list.total > list.contacts.length && (
          <SearchForm
            label={`Search the ${list.total} addresses by name or email address`}
            text={text}
            onText={setText}
            onSearch={() => void search()}
            searching={asked.searching}
          />
        )}
        {asked.problem && (
          <p role="alert" className="text-destructive text-sm">
            {asked.problem}
          </p>
        )}
        <div className="max-h-[55vh] overflow-y-auto rounded-lg border">
          <Table className="**:data-[slot='table-cell']:px-4 **:data-[slot='table-cell']:py-3 **:data-[slot='table-head']:px-4">
            <TableHeader>
              <TableRow className="bg-muted/40 hover:bg-muted/40">
                <TableHead className="text-muted-foreground">Name</TableHead>
                <TableHead className="text-muted-foreground">Email address</TableHead>
                <TableHead className="text-muted-foreground">
                  <span className="sr-only">Actions</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {shown.contacts.length === 0 ? (
                <TableRow>
                  <TableCell colSpan={3} className="text-muted-foreground h-20 text-center">
                    {asked.found ? "No name or address on this list matches." : "Nobody is on this list yet."}
                  </TableCell>
                </TableRow>
              ) : (
                shown.contacts.map((contact) => (
                  <TableRow key={contact.id}>
                    <TableCell className="font-medium whitespace-normal">{contact.name}</TableCell>
                    <TableCell className="break-all whitespace-normal">{contact.email}</TableCell>
                    <TableCell className="text-right">
                      <RowActions contact={contact} />
                    </TableCell>
                  </TableRow>
                ))
              )}
            </TableBody>
          </Table>
        </div>
        {shown.matching > shown.contacts.length && (
          <p className="text-muted-foreground text-sm">
            The first {shown.contacts.length} of {shown.matching} are shown. Search to find another.
          </p>
        )}
      </DialogContent>
    </Dialog>
  );
}

/**
 * One of the three lists of people whose email the firm wants to see first, as two buttons at the top of its
 * screen: one opens the list, and one adds to it. A priority contact and a VIP client are taken from Clio's address
 * book; only a lead source is typed in. The emails keep the page (DECISIONS.md 16.6).
 */
export function ContactButtons({ kind, list }: { kind: ContactKind; list: ContactList }) {
  return (
    <div className="flex flex-wrap items-center gap-2">
      <ListWindow kind={kind} list={list} />
      {kind === "lead" ? <LeadDialog /> : <ClioPicker kind={kind} />}
    </div>
  );
}
