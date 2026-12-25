import { Button, Modal, SecondaryButton } from "../../components/ui";
import { useDeleteConnection } from "./useConnections";

/** Asks before a connection and its saved credentials are removed. */
export default function DeleteConnection({ connection, onClose }: { connection: { id: string; name: string }; onClose: () => void }) {
  const del = useDeleteConnection();
  return (
    <Modal title="Delete connection" onClose={onClose} size="lg" footer={<>
      <SecondaryButton onClick={onClose}>Cancel</SecondaryButton>
      <Button className="!bg-rose-600 hover:!bg-rose-700" disabled={del.isPending} onClick={() => del.mutate(connection.id, { onSuccess: onClose })}>{del.isPending ? "Deleting…" : "Delete connection"}</Button>
    </>}>
      <p className="text-[13px] leading-5 text-slate-600 dark:text-slate-300">
        Remove <strong className="text-slate-900 dark:text-slate-100">{connection.name}</strong> and its saved credentials? The database is not touched.
      </p>
      {del.error && <p role="alert" className="mt-2 text-[13px] text-rose-600 dark:text-rose-400">{del.error.message}</p>}
    </Modal>
  );
}
