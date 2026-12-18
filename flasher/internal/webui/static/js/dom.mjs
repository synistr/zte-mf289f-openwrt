// Small, DOM-free helpers shared by the renderer and the controller.

export function esc(value) {
  return String(value ?? "")
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
}

export function fmtBytes(n) {
  if (!Number.isFinite(n) || n <= 0) return "0 B";
  if (n >= 1048576) return `${(n / 1048576).toFixed(2)} MiB`;
  if (n >= 1024) return `${(n / 1024).toFixed(1)} KiB`;
  return `${n} B`;
}

export function fmtSize(n) {
  if (!Number.isFinite(n) || n <= 0) return "0";
  if (n >= 1048576) return `${Math.round(n / 1048576)} MiB`;
  return `${Math.round(n / 1024)} KiB`;
}

const svg = (body, extra = "") =>
  `<svg class="ico${extra}" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${body}</svg>`;

// 16px line icons. Kept inline so the binary has no external assets.
export const ICON = {
  check: svg('<path d="M3.2 8.6 6.4 11.7 12.8 4.6"/>'),
  x: svg('<path d="M4.5 4.5 11.5 11.5M11.5 4.5 4.5 11.5"/>'),
  warn: svg('<path d="M8 2.2 14.3 13.3H1.7Z"/><path d="M8 6.4V9.2M8 11.3V11.4"/>'),
  info: svg('<circle cx="8" cy="8" r="6.2"/><path d="M8 7.3V11.2M8 4.9V5"/>'),
  dot: svg('<circle cx="8" cy="8" r="2.4" fill="currentColor" stroke="none"/>'),
  circle: svg('<circle cx="8" cy="8" r="5.5"/>'),
  lock: svg('<rect x="3.2" y="7.2" width="9.6" height="6.6" rx="1.6"/><path d="M5.3 7.2V5.4a2.7 2.7 0 0 1 5.4 0v1.8"/>'),
  chevron: svg('<path d="M6 3.5 10.5 8 6 12.5"/>', " ico-chevron"),
  arrow: svg('<path d="M3 8h10M9 4l4 4-4 4"/>'),
  back: svg('<path d="M13 8H3M7 4 3 8l4 4"/>'),
  eye: svg('<path d="M1.5 8S4 3.5 8 3.5 14.5 8 14.5 8 12 12.5 8 12.5 1.5 8 1.5 8Z"/><circle cx="8" cy="8" r="2"/>'),
  download: svg('<path d="M8 2.5v7.5M4.8 7 8 10.2 11.2 7M2.8 13.2h10.4"/>'),
  bolt: svg('<path d="M9 1.8 3.5 9h4l-.6 5.2L12.5 7h-4Z"/>'),
  copy: svg('<rect x="5.2" y="5.2" width="8" height="8.6" rx="1.4"/><path d="M10.8 5.2V3.6c0-.8-.6-1.4-1.4-1.4H4c-.8 0-1.4.6-1.4 1.4v6.2c0 .8.6 1.4 1.4 1.4h1.2"/>'),
  sun: svg('<circle cx="8" cy="8" r="2.8"/><path d="M8 1.5v1.4M8 13.1v1.4M1.5 8h1.4M13.1 8h1.4M3.4 3.4l1 1M11.6 11.6l1 1M3.4 12.6l1-1M11.6 4.4l1-1"/>'),
  moon: svg('<path d="M13.2 9.8A5.6 5.6 0 0 1 6.2 2.8a5.6 5.6 0 1 0 7 7Z"/>'),
  auto: svg('<circle cx="8" cy="8" r="6"/><path d="M8 2v12" /><path d="M8 2a6 6 0 0 1 0 12Z" fill="currentColor" stroke="none"/>'),
  router: svg('<rect x="1.8" y="8.6" width="12.4" height="4.6" rx="1.2"/><path d="M4.6 10.9h.1M7 10.9h.1M5 8.6 3.6 3.4M11 8.6l1.4-5.2"/>'),
  chip: svg('<rect x="4" y="4" width="8" height="8" rx="1.2"/><path d="M6 1.8V4M10 1.8V4M6 12v2.2M10 12v2.2M1.8 6H4M1.8 10H4M12 6h2.2M12 10h2.2"/>'),
  shield: svg('<path d="M8 1.8 13 3.6v4c0 3.2-2.1 5.6-5 6.6-2.9-1-5-3.4-5-6.6v-4Z"/><path d="M5.8 8.1 7.4 9.7 10.4 6.4"/>'),
  plug: svg('<path d="M5.5 1.8v3M10.5 1.8v3M3.8 4.8h8.4v2.6a4.2 4.2 0 0 1-8.4 0Z"/><path d="M8 11.6v2.6"/>'),
  log: svg('<path d="M3 3.5h10M3 6.5h10M3 9.5h7M3 12.5h5"/>'),
  close: svg('<path d="M4.5 4.5 11.5 11.5M11.5 4.5 4.5 11.5"/>'),
  external: svg('<path d="M9 2.5h4.5V7M13.5 2.5 7.5 8.5M11.5 9.5v3.3c0 .4-.3.7-.7.7H3.2c-.4 0-.7-.3-.7-.7V5.2c0-.4.3-.7.7-.7h3.3"/>'),
  crumb: svg('<path d="M6 3.5 10.5 8 6 12.5"/>', " ico-crumb"),
};
