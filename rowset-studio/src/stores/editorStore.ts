// Editor UI state only (per the state rule: server data lives in TanStack Query,
// ephemeral UI state lives here in Zustand).
import { create } from "zustand";

const ACTIVE_CONNECTION_KEY = "rowset.editor.activeConnection";

interface EditorState {
  activeConnectionId: string | null;
  setActiveConnection: (id: string | null) => void;
}

export const useEditorStore = create<EditorState>((set) => ({
  activeConnectionId: localStorage.getItem(ACTIVE_CONNECTION_KEY),
  setActiveConnection: (activeConnectionId) => {
    if (activeConnectionId) localStorage.setItem(ACTIVE_CONNECTION_KEY, activeConnectionId);
    else localStorage.removeItem(ACTIVE_CONNECTION_KEY);
    set({ activeConnectionId });
  },
}));
