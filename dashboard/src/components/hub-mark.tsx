/**
 * The hub's mark: a cut gem whose four facets run from the tile's edges to
 * one point, as conversations from every client meet at the hub. It is drawn
 * in the manner of the Obsidian block's own glossy tile, in violet so it is
 * not taken for a provider's logo or a status colour.
 */
export function HubMark({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 64 64" aria-hidden className={className}>
      <defs>
        <clipPath id="hub-mark-tile">
          <rect width="64" height="64" rx="15" />
        </clipPath>
        <linearGradient id="hub-mark-top" x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#b9a6ff" />
          <stop offset="1" stopColor="#6f52ea" />
        </linearGradient>
        <linearGradient id="hub-mark-left" x1="0" y1="0" x2="1" y2="1">
          <stop offset="0" stopColor="#ddd1ff" />
          <stop offset="1" stopColor="#9b80ff" />
        </linearGradient>
        <linearGradient id="hub-mark-right" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0" stopColor="#3a1f9a" />
          <stop offset="1" stopColor="#7c62f0" />
        </linearGradient>
        <linearGradient id="hub-mark-bottom" x1="0" y1="0" x2="1" y2="0">
          <stop offset="0" stopColor="#24125e" />
          <stop offset="1" stopColor="#5a3fd0" />
        </linearGradient>
        <radialGradient id="hub-mark-glow" gradientUnits="userSpaceOnUse" cx="56" cy="60" r="34">
          <stop offset="0" stopColor="#e2d8ff" stopOpacity=".85" />
          <stop offset="1" stopColor="#e2d8ff" stopOpacity="0" />
        </radialGradient>
        <radialGradient id="hub-mark-node" gradientUnits="userSpaceOnUse" cx="42" cy="40" r="11">
          <stop offset="0" stopColor="#fff" />
          <stop offset=".35" stopColor="#fff" stopOpacity=".9" />
          <stop offset="1" stopColor="#f1ecff" stopOpacity="0" />
        </radialGradient>
      </defs>
      <g clipPath="url(#hub-mark-tile)">
        <polygon points="0,0 64,0 42,40" fill="url(#hub-mark-top)" />
        <polygon points="0,0 42,40 0,64" fill="url(#hub-mark-left)" />
        <polygon points="64,0 64,64 42,40" fill="url(#hub-mark-right)" />
        <polygon points="0,64 42,40 64,64" fill="url(#hub-mark-bottom)" />
        <rect width="64" height="64" fill="url(#hub-mark-glow)" />
        <circle cx="42" cy="40" r="11" fill="url(#hub-mark-node)" />
      </g>
      <rect
        x="1"
        y="1"
        width="62"
        height="62"
        rx="14"
        fill="none"
        stroke="#fff"
        strokeOpacity=".24"
        strokeWidth="2"
      />
    </svg>
  );
}
