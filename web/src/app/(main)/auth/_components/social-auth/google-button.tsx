import Image from "next/image";

import { cn } from "cn";

import { Button } from "@/components/ui/button";

import { AUTH_BUTTON } from "../auth-shell";
import google from "../google.svg";

export function GoogleButton({ className, ...props }: React.ComponentProps<typeof Button>) {
  return (
    <Button variant="outline" className={cn(AUTH_BUTTON, "gap-2 shadow-[0_1px_1px_#00000008]", className)} {...props}>
      Sign in with Google
      <span className="flex size-6 items-center justify-center">
        <Image src={google} alt="" />
      </span>
    </Button>
  );
}
