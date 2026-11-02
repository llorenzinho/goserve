import { useEffect, type ReactNode } from "react";
import { useAuth } from "react-oidc-context";

// Starts the login when the user is not signed in, then renders children.
export function RequireAuth({ children }: { children: ReactNode }) {
  const auth = useAuth();

  useEffect(() => {
    if (!auth.isLoading && !auth.isAuthenticated && !auth.activeNavigator && !auth.error) {
      void auth.signinRedirect({ state: { returnTo: window.location.pathname + window.location.search } });
    }
  }, [auth]);

  if (auth.error) return <p className="error">Sign-in failed: {auth.error.message}</p>;
  if (!auth.isAuthenticated) return <p>Signing in…</p>;
  return <>{children}</>;
}
