// Loaded by `npm test`, so that Node can import the app's own files. It does the three things the Next.js
// compiler does for them: the "@/" alias, imports without a file extension, and the server-only modules.
import { existsSync } from "node:fs";
import { registerHooks } from "node:module";
import { fileURLToPath } from "node:url";

const src = new URL("../", import.meta.url);

/** Next.js modules that only work inside a request. */
const stubs = {
  "server-only": "",
  "next/cache": "export const refresh = () => globalThis.onRefresh?.();",
  "next/headers":
    "export const cookies = async () => globalThis.testCookieStore ?? new Map(globalThis.testCookies ?? []); export const headers = async () => new Headers(globalThis.testHeaders);",
  "next/navigation": "export const redirect = (to) => { throw new Error('redirect ' + to); };",
  "next/server": "export const connection = async () => {};",
};

registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier in stubs) {
      return { url: `data:text/javascript,${encodeURIComponent(stubs[specifier])}`, shortCircuit: true };
    }
    if (specifier.startsWith("@/") || specifier.startsWith(".")) {
      const url = specifier.startsWith("@/") ? new URL(specifier.slice(2), src) : new URL(specifier, context.parentURL);
      const withExtension = new URL(`${url.href}.ts`);
      if (existsSync(fileURLToPath(withExtension))) return nextResolve(withExtension.href, context);
    }
    return nextResolve(specifier, context);
  },
});
