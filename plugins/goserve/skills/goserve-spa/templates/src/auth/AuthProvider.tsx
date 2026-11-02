import type { ReactNode } from "react";
import { AuthProvider as OidcProvider } from "react-oidc-context";
import { WebStorageStateStore, type User } from "oidc-client-ts";
import { config } from "../config";

// Authorization code + PKCE against the IdP (ZITADEL in production, the mock
// IdP of docker-compose in development). Tokens stay in sessionStorage; the
// access token is sent to the gateway, which forwards it unchanged to the
// services (they verify it, see the goken skill).
const oidcConfig = {
  authority: config.oidc.authority,
  client_id: config.oidc.clientId,
  scope: config.oidc.scope,
  redirect_uri: `${window.location.origin}/auth/callback`,
  post_logout_redirect_uri: window.location.origin,
  automaticSilentRenew: true,
  userStore: new WebStorageStateStore({ store: window.sessionStorage }),
  // Drop ?code=&state= from the URL and go back where the login started.
  onSigninCallback: (user: User | void) => {
    const target = (user?.state as { returnTo?: string } | undefined)?.returnTo ?? "/";
    window.history.replaceState({}, document.title, target);
  },
};

export function AuthProvider({ children }: { children: ReactNode }) {
  return <OidcProvider {...oidcConfig}>{children}</OidcProvider>;
}
