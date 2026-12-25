import { useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { Icon } from "../../components/Icon";
import { dismissesMenu } from "../../components/menuDismiss";
import { useMenuPortalStyle } from "../../components/menuPortal";
import { changeGridSettings, useGridSettings } from "../../stores/gridSettings";
import { densities, densityOrder } from "./gridLayout";

/** The View button of the result toolbar: how grids are shown, everywhere. */
export default function GridSettingsMenu() {
  const [open, setOpen] = useState(false);
  const container = useRef<HTMLDivElement>(null);
  const button = useRef<HTMLButtonElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const style = useMenuPortalStyle(open, container, 280);
  const { density, digitGroups, unsaved } = useGridSettings();
  useEffect(() => {
    if (!open) return;
    // Its place is not set yet: scrolling to it would move the whole page.
    panel.current?.focus({ preventScroll: true });
    const close = (event: MouseEvent | KeyboardEvent) => {
      if (event instanceof KeyboardEvent) {
        if (event.key !== "Escape") return;
        button.current?.focus();
      } else if (!dismissesMenu(event.target as Node, [container.current, panel.current])) return;
      setOpen(false);
    };
    document.addEventListener("mousedown", close);
    document.addEventListener("keydown", close);
    return () => { document.removeEventListener("mousedown", close); document.removeEventListener("keydown", close); };
  }, [open]);
  return (
    <div ref={container} className="relative">
      <button ref={button} type="button" aria-haspopup="dialog" aria-expanded={open} title="Row density and number format of the grid" onClick={() => setOpen(value => !value)} className="flex h-6 items-center gap-1 rounded border border-slate-200 bg-white px-2 font-medium text-slate-600 transition hover:bg-slate-50 hover:text-slate-900 dark:border-slate-800 dark:bg-slate-900 dark:text-slate-300 dark:hover:bg-slate-800">
        <Icon name="gear" size={12} />
        View
      </button>
      {open && createPortal(
        <div ref={panel} role="dialog" aria-label="Grid settings" tabIndex={-1} style={style} className="fixed z-30 rounded-md border border-slate-200 bg-white p-3 text-[12px] text-slate-700 shadow-lg outline-none dark:border-slate-800 dark:bg-slate-900 dark:text-slate-200">
          <div id="grid-density" className="mb-1.5 font-medium">Row density</div>
          <div role="group" aria-labelledby="grid-density" className="flex gap-0.5 rounded-md border border-slate-200 p-0.5 dark:border-slate-700">
            {densityOrder.map(level => (
              <button key={level} type="button" aria-pressed={density === level} onClick={() => void changeGridSettings({ density: level })} className={`h-6 flex-1 rounded font-medium ${density === level ? "bg-sky-100 text-sky-800 dark:bg-sky-500/20 dark:text-sky-300" : "text-slate-600 hover:bg-slate-100 dark:text-slate-300 dark:hover:bg-slate-800"}`}>
                {densities[level].label}
              </button>
            ))}
          </div>
          <label className="mt-3 flex cursor-pointer items-center justify-between gap-2" title="Only the display changes: copies and exports keep the plain number.">
            <span className="font-medium">Thousand separator</span>
            <input type="checkbox" checked={digitGroups} onChange={event => void changeGridSettings({ digitGroups: event.target.checked })} />
          </label>
          <div className="mt-1 tabular-nums text-slate-500 dark:text-slate-400">1234567 → 1 234 567</div>
          {unsaved && <p role="status" className="mt-2 text-amber-700 dark:text-amber-300">Not stored by Rowset; kept in this browser.</p>}
        </div>,
        document.body,
      )}
    </div>
  );
}
