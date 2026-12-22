import { useEffect, useState, type CSSProperties, type RefObject } from "react";

// Small toolbar menus render into a body-level portal at a viewport-clamped
// fixed position, rather than a plain `absolute` child - the toolbar sits in
// a narrow, overflow-hidden pane, and an absolute menu gets sliced off by
// that pane's edge instead of just running out of window.
export function useMenuPortalStyle(open: boolean, container: RefObject<HTMLDivElement | null>, width: number): CSSProperties {
  const [style, setStyle] = useState<CSSProperties>({});
  useEffect(() => {
    if (!open) return;
    function position() {
      const rect = container.current?.getBoundingClientRect();
      if (!rect) return;
      const viewportPadding = 8;
      const left = Math.min(Math.max(viewportPadding, rect.right - width), window.innerWidth - width - viewportPadding);
      setStyle({ position: "fixed", top: rect.bottom + 4, left, width });
    }
    position();
    window.addEventListener("resize", position);
    window.addEventListener("scroll", position, true);
    return () => {
      window.removeEventListener("resize", position);
      window.removeEventListener("scroll", position, true);
    };
  }, [open, container, width]);
  return style;
}
