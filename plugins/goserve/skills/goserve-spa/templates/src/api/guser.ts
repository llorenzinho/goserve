import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ApiError, useApi } from "./client";

// GUser through the gateway route /api/guser (-> GUser /guser/v1). Minimal
// typed calls for the self-service profile; for everything else use the
// GUser SDK (@llorenzinho/guser-sdk, see the guser skill) with
// baseUrl "/api/guser" and the same access token.
export interface Me {
  id: string;
  email: string;
  display_name?: string;
  status: string;
}

export function useMe() {
  const api = useApi();
  return useQuery<Me | null, ApiError>({
    queryKey: ["guser", "me"],
    queryFn: async () => {
      try {
        return await api<Me>("/guser/me");
      } catch (e) {
        // First visit: the identity is not linked to a GUser user yet.
        if (e instanceof ApiError && e.code === "not_registered") return null;
        throw e;
      }
    },
  });
}

export function useRegisterMe() {
  const api = useApi();
  const qc = useQueryClient();
  return useMutation<Me, ApiError, { email: string; display_name?: string }>({
    mutationFn: (body) => api<Me>("/guser/me", { method: "POST", body: JSON.stringify(body) }),
    onSuccess: (me) => qc.setQueryData(["guser", "me"], me),
  });
}
