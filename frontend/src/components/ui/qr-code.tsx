import { qrMatrix, qrPath } from "@/lib/qr";

/**
 * A QR code drawn in the page (no image service ever sees the text):
 * dark modules on white with the standard quiet zone, so phones read it
 * on either theme.
 */
export function QrCode({ text, size = 168, label, className = "" }: { text: string; size?: number; label: string; className?: string }) {
  let m: boolean[][];
  try {
    m = qrMatrix(text, "M");
  } catch {
    return null;
  }
  const quiet = 4;
  const n = m.length + quiet * 2;
  return (
    <svg role="img" aria-label={label} viewBox={`0 0 ${n} ${n}`} width={size} height={size} shapeRendering="crispEdges" className={`block bg-white ${className}`}>
      <rect width={n} height={n} fill="#ffffff" />
      <path d={qrPath(m, quiet)} fill="#15161a" />
    </svg>
  );
}
