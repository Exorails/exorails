import { PIXELS, type PixName, type Sprite } from "@/lib/pixels";

type Props = {
  /** How many CSS pixels one pixel of the grid takes: a whole number stays crisp. */
  scale?: number;
  /** Names the icon for screen readers; without it the icon is decoration. */
  label?: string;
  className?: string;
} & ({ name: PixName; sprite?: never } | { sprite: Sprite; name?: never });

/**
 * A pixel icon as inline SVG, in the current text color:
 * <Pix name="key" scale={2} className="text-accent" />. Works in server and
 * client components.
 */
export function Pix({ name, sprite, scale = 2, label, className = "" }: Props) {
  const s = sprite ?? PIXELS[name];
  return (
    <svg
      width={s.w * scale}
      height={s.h * scale}
      viewBox={`0 0 ${s.w} ${s.h}`}
      className={`px-pix ${className}`}
      fill="currentColor"
      shapeRendering="crispEdges"
      role={label ? "img" : undefined}
      aria-label={label}
      aria-hidden={label ? undefined : true}
      focusable="false"
    >
      <path d={s.d} />
    </svg>
  );
}
