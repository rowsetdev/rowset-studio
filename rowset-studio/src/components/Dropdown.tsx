// The one dropdown every screen uses: a styled trigger and a floating listbox.
// A native <select> opens the operating system's own menu, which ignores the
// app's theme, so ESLint rejects it; use this, or Select from ui.tsx.
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Icon } from "./Icon";

export interface Option {
  value: string;
  label: string;
  hint?: string;
  disabled?: boolean;
}

/** Longer lists than this get a search box, in place of a native select's type-ahead. */
const searchFrom = 12;

const sizes = {
  md: { trigger: "h-8 px-2.5 text-[13px]", option: "px-2 py-1.5 text-[13px]" },
  sm: { trigger: "h-7 px-2 text-xs", option: "px-2 py-1 text-xs" },
};

export function Dropdown({
  value,
  onChange,
  options,
  placeholder = "Select…",
  disabled = false,
  className = "",
  searchable = options.length > searchFrom,
  size = "md",
  id,
  style,
  menuMinWidth,
  ariaLabel,
}: {
  value: string;
  onChange: (value: string) => void;
  options: Option[];
  placeholder?: string;
  disabled?: boolean;
  className?: string;
  searchable?: boolean;
  size?: keyof typeof sizes;
  id?: string;
  style?: React.CSSProperties;
  menuMinWidth?: number;
  ariaLabel?: string;
}) {
  const [open, setOpen] = useState(false);
  const [search, setSearch] = useState("");
  const ref = useRef<HTMLDivElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const [menuStyle, setMenuStyle] = useState<React.CSSProperties>({});
  const selected = options.find((o) => o.value === value);
  const visibleOptions = search
    ? options.filter((option) => `${option.label} ${option.hint ?? ""}`.toLowerCase().includes(search.toLowerCase()))
    : options;

  useEffect(() => {
    if (!open) setSearch("");
  }, [open]);

  useEffect(() => {
    if (!open) return;
    function onDoc(e: MouseEvent) {
      if (
        ref.current &&
        !ref.current.contains(e.target as Node) &&
        !menuRef.current?.contains(e.target as Node)
      ) setOpen(false);
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === "Escape") setOpen(false);
      if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
      const items = [...(menuRef.current?.querySelectorAll<HTMLButtonElement>("button:not(:disabled)") ?? [])];
      if (!items.length) return;
      e.preventDefault();
      const step = e.key === "ArrowDown" ? 1 : -1;
      const at = items.indexOf(document.activeElement as HTMLButtonElement);
      const from = at < 0 ? items.findIndex((item) => item.dataset.selected) : at;
      items[from < 0 ? (step > 0 ? 0 : items.length - 1) : (from + step + items.length) % items.length].focus();
    }
    document.addEventListener("mousedown", onDoc);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDoc);
      document.removeEventListener("keydown", onKey);
    };
  }, [open]);

  // Before the first paint: a menu painted without its place would sit at the
  // end of the page for one frame, stretching it so the whole screen jumps.
  useLayoutEffect(() => {
    if (!open) return;
    function positionMenu() {
      const rect = ref.current?.getBoundingClientRect();
      if (!rect) return;
      const estimatedHeight = Math.min(256, Math.max(40, options.length * 36 + 8 + (searchable ? 36 : 0)));
      const openAbove = window.innerHeight - rect.bottom < estimatedHeight && rect.top > estimatedHeight;
      const viewportPadding = 8;
      const width = Math.min(Math.max(rect.width, menuMinWidth ?? 160), window.innerWidth - viewportPadding * 2);
      const left = Math.min(Math.max(viewportPadding, rect.left), window.innerWidth - width - viewportPadding);
      setMenuStyle({
        position: "fixed",
        left,
        top: openAbove ? rect.top - estimatedHeight - 4 : rect.bottom + 4,
        width,
      });
    }
    positionMenu();
    window.addEventListener("resize", positionMenu);
    window.addEventListener("scroll", positionMenu, true);
    return () => {
      window.removeEventListener("resize", positionMenu);
      window.removeEventListener("scroll", positionMenu, true);
    };
  }, [menuMinWidth, open, options.length, searchable]);

  return (
    <div ref={ref} className={`relative ${className}`} style={style} data-rowset-dropdown-open={open ? "true" : undefined}>
      <button
        type="button"
        id={id}
        aria-label={ariaLabel}
        aria-haspopup="listbox"
        data-value={value}
        aria-expanded={open}
        disabled={disabled}
        onClick={() => setOpen((o) => !o)}
        onKeyDown={(event) => { if (!open && event.key === "ArrowDown") { event.preventDefault(); event.stopPropagation(); setOpen(true); } }}
        className={`flex ${sizes[size].trigger} w-full items-center justify-between gap-2 rounded-md border border-slate-200 bg-white text-slate-800 transition hover:border-slate-300 focus:border-cyan-500 focus:outline-none disabled:cursor-not-allowed disabled:opacity-60 dark:border-slate-800 dark:bg-slate-950 dark:text-slate-100 dark:hover:border-slate-700 ${
          open ? "border-cyan-500 dark:border-cyan-500" : ""
        }`}
      >
        <span className={`truncate ${selected ? "" : "text-slate-400"}`} title={selected?.label}>{selected ? selected.label : placeholder}</span>
        <Icon name="chevron-down" size={14} className={`shrink-0 text-slate-400 transition ${open ? "rotate-180" : ""}`} />
      </button>

      {open && createPortal(
        <div ref={menuRef} role="listbox" aria-label={ariaLabel} style={menuStyle} className="fixed z-[100] max-h-64 overflow-auto rounded-lg border border-slate-200 bg-white p-1 shadow-lg dark:border-slate-700 dark:bg-slate-900">
          {searchable && (
            <input
              autoFocus
              value={search}
              onChange={(event) => setSearch(event.target.value)}
              onKeyDown={(event) => {
                const first = visibleOptions.find((option) => !option.disabled);
                if (event.key !== "Enter" || !first) return;
                event.preventDefault();
                onChange(first.value);
                setOpen(false);
              }}
              placeholder="Search…"
              className="mb-1 h-8 w-full rounded-md border border-slate-200 bg-white px-2 text-[13px] outline-none focus:border-cyan-500 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
            />
          )}
          {visibleOptions.length === 0 && <div className="px-2 py-1.5 text-[13px] text-slate-400">No matches</div>}
          {visibleOptions.map((o) => {
            const active = o.value === value;
            return (
              <button
                key={o.value}
                type="button"
                role="option"
                aria-selected={active}
                disabled={o.disabled}
                data-value={o.value}
                data-selected={active || undefined}
                onClick={() => {
                  onChange(o.value);
                  setOpen(false);
                  setSearch("");
                }}
                className={`flex w-full items-center justify-between gap-3 rounded-md ${sizes[size].option} text-left transition disabled:cursor-not-allowed disabled:opacity-40 ${
                  active
                    ? "bg-cyan-50 text-slate-900 dark:bg-cyan-500/15 dark:text-slate-50"
                    : "text-slate-700 hover:bg-slate-100 dark:text-slate-300 dark:hover:bg-slate-800"
                }`}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <span className="min-w-0 whitespace-normal break-words" title={o.label}>{o.label}</span>
                  {o.hint && <span className="shrink-0 text-[11px] text-slate-400">{o.hint}</span>}
                </span>
                {active && <Icon name="check" size={13} className="shrink-0 text-cyan-600 dark:text-cyan-300" />}
              </button>
            );
          })}
        </div>,
        document.body,
      )}
    </div>
  );
}
