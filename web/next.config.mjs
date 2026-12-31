// When the installation is reached under another host name than 127.0.0.1, through a tunnel
// for example, scripts/dev passes that host here. The development server otherwise refuses
// its own scripts and form actions to a page that was opened under a name it does not know.
const otherHost = process.env.LUXORA_DEV_ORIGIN ? [process.env.LUXORA_DEV_ORIGIN] : [];

/** @type {import('next').NextConfig} */
const nextConfig = {
  allowedDevOrigins: otherHost,
  experimental: {
    // Files for a new conversation go through a Server Action: 20 MB of them, and the form around them. src/proxy.ts
    // runs before it, and Next.js would cut what passes a proxy at 10 MB without an error.
    serverActions: { allowedOrigins: otherHost, bodySizeLimit: "25mb" },
    proxyClientMaxBodySize: "25mb",
  },
  // The development server otherwise writes every Server Action into its log with what it was given: a new
  // password, an AI key. This installation runs the development server (CLAUDE.md, rule 13), so that is off.
  logging: { serverFunctions: false },
  // A small server with only the files it needs, for web/Dockerfile.
  output: "standalone",
  reactCompiler: true,
  compiler: {
    removeConsole: process.env.NODE_ENV === "production",
  },
  async redirects() {
    // The email dashboard is the first screen. A visitor who must sign in is sent there by src/proxy.ts first.
    return ["/", "/dashboard"].map((source) => ({
      source,
      destination: "/dashboard/overview",
      permanent: false,
    }));
  },
};

export default nextConfig;
