/** The Exorails mark and wordmark, drawn on the pixel grid (design/exorails/exorails-mark.js). */
export type MarkOptions = {
  /** Pixel unit: 4 in the nav, 9 for a hero. */
  u?: number;
  /** CSS scale of the drawn pixels. */
  scale?: number;
  dark?: boolean;
  /** Animation phase offset in seconds, so two marks are not in sync. */
  phase?: number;
  fps?: number;
  /** The block alone, without the tools on top (drawn by default below u = 3). */
  simple?: boolean;
  pad?: number;
  ink?: [number, number, number];
  accent?: [number, number, number];
  bg?: [number, number, number] | null;
  inkHex?: string;
  accentHex?: string;
  bgHex?: string;
};

export type MarkAPI = {
  draw: (cv: HTMLCanvasElement, o?: MarkOptions) => { W: number; H: number };
  animate: (cv: HTMLCanvasElement, o?: MarkOptions) => void;
  stop: (cv: HTMLCanvasElement) => void;
  word: (cv: HTMLCanvasElement, text: string, o?: { scale?: number; dark?: boolean; inkHex?: string }) => { W: number; H: number };
  svg: (o?: MarkOptions) => string;
  wordSvg: (text: string, o?: { scale?: number; dark?: boolean; inkHex?: string }) => string;
};

declare global {
  interface Window {
    ExorailsMark?: MarkAPI;
  }
}

export {};
