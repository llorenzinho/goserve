// Build-time configuration (Vite env, see .env.development / .env.production).
// Everything here is public: it ends up in the bundle.
function required(name: string, value: string | undefined): string {
  if (!value) throw new Error(`missing build-time variable ${name}`);
  return value;
}

export const config = {
  oidc: {
    authority: required("VITE_OIDC_ISSUER", import.meta.env.VITE_OIDC_ISSUER),
    clientId: required("VITE_OIDC_CLIENT_ID", import.meta.env.VITE_OIDC_CLIENT_ID),
    scope: import.meta.env.VITE_OIDC_SCOPE || "openid profile email",
  },
  // Same-origin API root published by goserve: never an absolute URL, so the
  // browser needs no CORS and dev/prod differ only by host.
  apiBase: import.meta.env.VITE_API_BASE || "/api",
};
