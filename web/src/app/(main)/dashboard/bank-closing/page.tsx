import type { Metadata } from "next";

import { getMe } from "../_components/me";
import { BankClosing } from "./_components/bank-closing";
import { getBankFiles } from "./_components/data";

export const metadata: Metadata = { title: "Bank Closing Status" };

export default async function Page() {
  const [files, me] = await Promise.all([getBankFiles(), getMe()]);
  return <BankClosing files={files} firmName={me.firmName} />;
}
