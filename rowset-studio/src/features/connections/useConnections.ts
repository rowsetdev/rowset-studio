import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  ConnectionInput,
  createConnection,
  createDataset,
  deleteConnection,
  duplicateConnection,
  listConnections,
  testConnection,
  updateConnection,
} from "./api";

const KEY = ["connections"];

export function useConnections() {
  return useQuery({ queryKey: KEY, queryFn: listConnections });
}

export function useCreateConnection() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (input: ConnectionInput) => createConnection(input),
    onSuccess: () => qc.invalidateQueries({ queryKey: KEY }),
  });
}

export function useCreateDataset() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ file, name }: { file: File; name: string }) => createDataset(file, name),
    onSuccess: () => qc.invalidateQueries({ queryKey: KEY }),
  });
}

export function useUpdateConnection() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, input }: { id: string; input: ConnectionInput }) => updateConnection(id, input),
    onSuccess: (_, { id }) => {
      // The connection may point at another server now, so what was read from it is stale.
      void qc.invalidateQueries({ queryKey: ["databases", id] });
      void qc.invalidateQueries({ queryKey: ["schema", id] });
      return qc.invalidateQueries({ queryKey: KEY });
    },
  });
}

export function useDuplicateConnection() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ id, input }: { id: string; input: ConnectionInput }) => duplicateConnection(id, input),
    onSuccess: () => qc.invalidateQueries({ queryKey: KEY }),
  });
}

export function useDeleteConnection() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => deleteConnection(id),
    onSuccess: () => qc.invalidateQueries({ queryKey: KEY }),
  });
}

export function useTestConnection() {
  return useMutation({ mutationFn: (id: string) => testConnection(id) });
}
