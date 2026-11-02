import { useState, type FormEvent } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, useApi } from "../api/client";

// The app's own API: gateway route /api/__BACKEND_SLUG__ -> the backend's
// /__BACKEND_SLUG__/v1 (go-cloud-run-template example resource "items").
// Adapt the types to the backend's contract.
interface Item {
  id: string;
  name: string;
}

export function Items() {
  const api = useApi();
  const qc = useQueryClient();
  const [name, setName] = useState("");

  const items = useQuery<{ items: Item[] }, ApiError>({
    queryKey: ["items"],
    queryFn: () => api("/__BACKEND_SLUG__/items"),
  });
  const create = useMutation<Item, ApiError, string>({
    mutationFn: (n) => api("/__BACKEND_SLUG__/items", { method: "POST", body: JSON.stringify({ name: n }) }),
    onSuccess: () => {
      setName("");
      void qc.invalidateQueries({ queryKey: ["items"] });
    },
  });

  const submit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate(name);
  };

  return (
    <section>
      <h2>Items</h2>
      <form onSubmit={submit}>
        <input value={name} required onChange={(e) => setName(e.target.value)} placeholder="New item" />
        <button type="submit" disabled={create.isPending}>Add</button>
      </form>
      {create.isError && <p className="error">{create.error.message}</p>}
      {items.isPending && <p>Loading…</p>}
      {items.isError && <p className="error">Backend error ({items.error.status}): {items.error.message}</p>}
      <ul>{items.data?.items?.map((it) => <li key={it.id}>{it.name}</li>)}</ul>
    </section>
  );
}
