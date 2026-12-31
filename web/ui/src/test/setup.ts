import { afterEach } from "vitest";
import { cleanup } from "@testing-library/react";

afterEach(() => {
  cleanup();
  window.localStorage.clear();
});

/* jsdom 27 has Blob but no Blob.prototype.text; the file preview reads a
   fetched Response as a blob, as it does in the browser. */
if (typeof Blob !== "undefined" && typeof Blob.prototype.text !== "function") {
  Blob.prototype.text = function (this: Blob) {
    return new Promise<string>((resolve, reject) => {
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result ?? ""));
      reader.onerror = () => reject(reader.error);
      reader.readAsText(this);
    });
  };
}

/* jsdom has no HTML Popover API, and its user-agent stylesheet keeps
   [popover] elements hidden until :popover-open matches — which it never does.
   Stand in for the API so the top-layer menus stay visible and queryable. */
if (typeof HTMLElement !== "undefined" && !HTMLElement.prototype.showPopover) {
  HTMLElement.prototype.showPopover = function (this: HTMLElement) {
    this.style.display = "block";
  };
  HTMLElement.prototype.hidePopover = function (this: HTMLElement) {
    this.style.display = "none";
  };
}
