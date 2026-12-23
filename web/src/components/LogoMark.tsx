/** The dbpad mark: result rows bending into a "d", in the icon's mint to violet. */
export function LogoMark({ size }: { size: number }) {
  return (
    <svg width={size} height={size} viewBox="14 18 90 84" fill="none" aria-hidden="true" class="shrink-0">
      <defs>
        <linearGradient id="dbpad-mark" gradientUnits="userSpaceOnUse" x1="20" y1="24" x2="100" y2="96">
          <stop offset="0" stop-color="rgb(var(--brand-mint))" />
          <stop offset="0.5" stop-color="rgb(var(--brand-blue))" />
          <stop offset="1" stop-color="rgb(var(--brand-violet))" />
        </linearGradient>
      </defs>
      <g stroke="url(#dbpad-mark)" stroke-width="8" stroke-linecap="round">
        <path d="M20 24 H64 A36 36 0 0 1 64 96 H20" />
        <path d="M20 38 H64 A22 22 0 0 1 64 82 H20" />
        <path d="M20 52 H64 A8 8 0 0 1 64 68 H20" />
      </g>
    </svg>
  );
}
