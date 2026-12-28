// When the installation is reached under another host name than 127.0.0.1, through a tunnel
// for example, scripts/dev passes that host here. The development server otherwise refuses
// its own scripts and form actions to a page that was opened under a name it does not know.
const otherHost = process.env.LUXORA_DEV_ORIGIN ? [process.env.LUXORA_DEV_ORIGIN] : [];

/** @type {import('next').NextConfig} */
const nextConfig = {
  allowedDevOrigins: otherHost,
  experimental: { serverActions: { allowedOrigins: otherHost } },
  // A small server with only the files it needs, for web/Dockerfile.
  output: "standalone",
  reactCompiler: true,
  compiler: {
    removeConsole: process.env.NODE_ENV === "production",
  },
  async redirects() {
    // The daily report is the first screen. A visitor who must sign in is sent there by src/proxy.ts first.
    return ["/", "/dashboard"].map((source) => ({
      source,
      destination: "/dashboard/daily-report",
      permanent: false,
    }));
  },
};

export default nextConfig;
