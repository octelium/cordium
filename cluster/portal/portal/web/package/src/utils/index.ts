const isDevVal = import.meta.env.MODE === "development";
import type { RpcError } from "@protobuf-ts/runtime-rpc";
import { notifications } from "@mantine/notifications";

import { MutationCache, QueryCache, QueryClient } from "@tanstack/react-query";
import { onMutationDenied, onQueryDenied } from "./authenticate";

export function isDev(): boolean {
  return isDevVal;
}

const isWebgl2SupportedFn = (() => {
  let isSupported = window.WebGL2RenderingContext ? undefined : false;
  return () => {
    if (isSupported === undefined) {
      const canvas = document.createElement("canvas");
      const gl = canvas.getContext("webgl2", {
        depth: false,
        antialias: false,
      });
      isSupported = gl instanceof window.WebGL2RenderingContext;
    }
    return isSupported;
  };
})();

export const isWebgl2Supported = isWebgl2SupportedFn();

export const onError = (err: RpcError) => {
  notifications.show({ color: "red", message: err.message });
};

export const queryClient = new QueryClient({
  queryCache: new QueryCache({ onError: onQueryDenied }),
  mutationCache: new MutationCache({ onError: onMutationDenied }),
  defaultOptions: {
    queries: {
      staleTime: 30000,
      retry: 1,
    },
  },
});

export const toNumOrZero = (arg: string | null | undefined): number => {
  if (!arg) {
    return 0;
  }

  try {
    return parseInt(arg, 10);
  } catch {
    return 0;
  }
};

let __domain: string | undefined;

export const getDomain = (): string => {
  if (isDev()) {
    return window.location.host;
  }

  if (__domain) {
    return __domain;
  }

  const domain = window.__OCTELIUM_GLOBALS__?.cluster?.domain;
  if (typeof domain !== "string" || domain.length === 0) {
    throw new Error("The cluster domain is unavailable");
  }

  __domain = domain;

  return __domain;
};

export const getAuthenticatorURL = (path: string): string =>
  isDev()
    ? `${window.location.origin}${path}`
    : `https://${getDomain()}${path}`;

export const truncateUtf8 = (
  input: string,
  maxBytes: number,
  options?: { suffix?: string },
) => {
  if (maxBytes <= 0) return "";

  const encoder = new TextEncoder();

  const suffix = options?.suffix ?? "";
  const suffixBytes = suffix ? encoder.encode(suffix).length : 0;

  const totalBytes = encoder.encode(input).length;
  if (totalBytes <= maxBytes) return input;

  const allowedForBody = Math.max(0, maxBytes - suffixBytes);

  let out = "";
  let used = 0;

  for (const ch of input) {
    const b = encoder.encode(ch).length;
    if (used + b > allowedForBody) break;
    out += ch;
    used += b;
  }

  if (suffix && used + suffixBytes <= maxBytes) {
    return out + suffix;
  }

  return out;
};

export const formatMegabytes = (megabytes: number): string => {
  if (megabytes <= 0) return "—";
  if (megabytes >= 1000) {
    const gb = megabytes / 1000;
    return `${Number.isInteger(gb) ? gb : gb.toFixed(1)} GB`;
  }
  return `${megabytes} MB`;
};

export const formatBytes = (bytes: number): string => {
  if (bytes <= 0) return "—";
  return formatMegabytes(Math.ceil(bytes / 1000000));
};

export const formatMillicores = (millicores: number): string => {
  if (millicores <= 0) return "—";
  if (millicores >= 1000) {
    const cores = millicores / 1000;
    return `${Number.isInteger(cores) ? cores : cores.toFixed(1)} vCPU`;
  }
  return `${millicores}m vCPU`;
};

export const pluralize = (count: number, singular: string, plural?: string) => {
  return count === 1 ? singular : (plural ?? `${singular}s`);
};
