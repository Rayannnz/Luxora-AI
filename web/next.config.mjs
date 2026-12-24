/** @type {import('next').NextConfig} */
const nextConfig = {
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
