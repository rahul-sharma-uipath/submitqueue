import type { NextConfig } from "next";
import path from "node:path";

const nextConfig: NextConfig = {
  experimental: {
    authInterrupts: true,
  },
  // Pages already wait for their data, so resolve titles before streaming rather
  // than leaving the document untitled until streamed metadata arrives.
  htmlLimitedBots: /.*/,
  output: "standalone",
  outputFileTracingRoot: path.join(import.meta.dirname, "../.."),
  outputFileTracingExcludes: {
    "*": ["**/node_modules/**"],
  },
  transpilePackages: ["@submitqueue/web-platform", "@submitqueue/web-service-shared", "@submitqueue/api", "@submitqueue/web-stovepipe"],
};

export default async function getNextConfig(): Promise<NextConfig> {
  const bazelBundler = process.env.STOVEPIPE_BAZEL_BUNDLER;
  if (bazelBundler === undefined) {
    return nextConfig;
  }

  const bazelConfig: NextConfig = {
    ...nextConfig,
    webpack(config) {
      // Bazel's dev server resolves workspace peers from the host package.
      if (bazelBundler === "webpack") {
        config.resolve.modules.push(path.join(import.meta.dirname, "node_modules"));
      } else {
        // Keep Next's loaders on the sandbox path so Node loads the native binding once.
        config.resolveLoader = { ...config.resolveLoader, symlinks: false };
      }
      return config;
    },
  };

  if (bazelBundler === "webpack") {
    return bazelConfig;
  }
  const { default: withRspack } = await import("next-rspack");
  return withRspack(bazelConfig);
}
