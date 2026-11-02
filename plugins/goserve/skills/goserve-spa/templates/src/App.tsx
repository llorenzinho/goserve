import { Link, Route, Routes } from "react-router";
import { useAuth } from "react-oidc-context";
import { RequireAuth } from "./auth/RequireAuth";
import { Home } from "./pages/Home";
import { Profile } from "./pages/Profile";
// @backend:begin
import { Items } from "./pages/Items";
// @backend:end
import { NotFound } from "./pages/NotFound";

// Client-side routes. goserve serves index.html for every extension-less path
// that is not a gateway route, so deep links work. Never use paths under /api:
// they belong to the gateway.
export function App() {
  const auth = useAuth();
  return (
    <div className="shell">
      <header>
        <strong>__APP_NAME__</strong>
        <nav>
          <Link to="/">Home</Link>
          <Link to="/profile">Profile</Link>
          {/* @backend:begin */}
          <Link to="/items">Items</Link>
          {/* @backend:end */}
        </nav>
        {auth.isAuthenticated ? (
          <button onClick={() => void auth.signoutRedirect()}>Sign out</button>
        ) : (
          <button onClick={() => void auth.signinRedirect()}>Sign in</button>
        )}
      </header>
      <main>
        <Routes>
          <Route path="/" element={<Home />} />
          {/* The OIDC provider completes the login on this route (onSigninCallback). */}
          <Route path="/auth/callback" element={<p>Signing in…</p>} />
          <Route path="/profile" element={<RequireAuth><Profile /></RequireAuth>} />
          {/* @backend:begin */}
          <Route path="/items" element={<RequireAuth><Items /></RequireAuth>} />
          {/* @backend:end */}
          <Route path="*" element={<NotFound />} />
        </Routes>
      </main>
    </div>
  );
}
