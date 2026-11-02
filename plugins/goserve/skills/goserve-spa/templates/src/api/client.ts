import { useAuth } from "react-oidc-context";
import { useCallback } from "react";
import { config } from "../config";

// Error envelope of the gateway ({"error": "..."}) and of the services behind
// it (GUser and go-cloud-run-template services add a machine-readable code).
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string | undefined,
    message: string,
    readonly retryAfterSeconds?: number,
  ) {
    super(message);
  }
}

type Json = Record<string, unknown>;

async function parseError(res: Response): Promise<ApiError> {
  let body: Json = {};
  try {
    body = (await res.json()) as Json;
  } catch {
    // non-JSON error (should not happen behind goserve)
  }
  const err = (body.error ?? body) as Json | string;
  const message = typeof err === "string" ? err : String(err.message ?? res.statusText);
  const code = typeof err === "string" ? undefined : (err.code as string | undefined);
  const retry = res.headers.get("Retry-After");
  return new ApiError(res.status, code, message, retry ? Number(retry) : undefined);
}

// apiFetch calls the gateway: path is relative to config.apiBase ("/api").
// The user's access token goes in Authorization; the gateway checks only its
// presence on protected routes and forwards it untouched.
export async function apiFetch<T>(path: string, init: RequestInit = {}, accessToken?: string): Promise<T> {
  const headers = new Headers(init.headers);
  headers.set("Accept", "application/json");
  if (init.body && !headers.has("Content-Type")) headers.set("Content-Type", "application/json");
  if (accessToken) headers.set("Authorization", `Bearer ${accessToken}`);

  const res = await fetch(`${config.apiBase}${path}`, { ...init, headers });
  if (!res.ok) throw await parseError(res);
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

// useApi binds apiFetch to the signed-in user's access token.
export function useApi() {
  const auth = useAuth();
  const token = auth.user?.access_token;
  return useCallback(<T,>(path: string, init?: RequestInit) => apiFetch<T>(path, init, token), [token]);
}
