import { useState, type FormEvent } from "react";
import { useAuth } from "react-oidc-context";
import { useMe, useRegisterMe } from "../api/guser";

// GUser self-service: GET /me, or POST /me on the first visit (not_registered).
export function Profile() {
  const auth = useAuth();
  const me = useMe();
  const register = useRegisterMe();
  const [email, setEmail] = useState(auth.user?.profile.email ?? "");

  if (me.isPending) return <p>Loading profile…</p>;
  if (me.isError) return <p className="error">GUser error ({me.error.status}): {me.error.message}</p>;

  if (me.data === null) {
    const submit = (e: FormEvent) => {
      e.preventDefault();
      register.mutate({ email, display_name: auth.user?.profile.name });
    };
    return (
      <form onSubmit={submit}>
        <h2>Create your profile</h2>
        <label>
          Email <input type="email" required value={email} onChange={(e) => setEmail(e.target.value)} />
        </label>
        <button type="submit" disabled={register.isPending}>Register</button>
        {register.isError && <p className="error">{register.error.message}</p>}
      </form>
    );
  }

  return (
    <section>
      <h2>Profile</h2>
      <dl>
        <dt>Email</dt>
        <dd>{me.data.email}</dd>
        <dt>Name</dt>
        <dd>{me.data.display_name || "—"}</dd>
        <dt>Status</dt>
        <dd>{me.data.status}</dd>
      </dl>
    </section>
  );
}
