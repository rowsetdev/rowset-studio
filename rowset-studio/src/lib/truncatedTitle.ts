// Text in Studio stays on one line (index.css). Where a line is too long for
// its place it ends in an ellipsis, and hovering it shows all of it.

const own = "data-full-text";

function show(event: Event) {
  for (let item = event.target as HTMLElement | null; item instanceof HTMLElement; item = item.parentElement) {
    if (item.title && !item.hasAttribute(own)) return; // it explains itself already
    if (item.scrollWidth > item.clientWidth && getComputedStyle(item).textOverflow === "ellipsis") {
      item.title = item.innerText.trim();
      item.setAttribute(own, "");
      return;
    }
    if (item.hasAttribute(own)) {
      item.removeAttribute(own);
      item.removeAttribute("title");
    }
  }
}

/** Gives every cut-off line its full text on hover and on keyboard focus. */
export function installTruncatedTitles() {
  document.addEventListener("mouseover", show, { passive: true });
  document.addEventListener("focusin", show, { passive: true });
}
