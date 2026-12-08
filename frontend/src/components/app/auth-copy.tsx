import type { ReactNode } from "react";
import { Panel } from "@/components/ui/primitives";

/** A sign-in screen: its headline, the line under it, and the lifted panel that holds the form. */
export function AuthCopy({ title, body, children }: { title: string; body: string; children: ReactNode }) {
  return (
    <>
      <h1 className="headline m-0 text-[length:clamp(32px,9vw,42px)]">{title}</h1>
      <p className="m-0 mt-3 max-w-[40ch] text-[16px] leading-[1.55] text-text" style={{ textWrap: "pretty" }}>
        {body}
      </p>
      <Panel lift className="mt-7" style={{ animation: "px-in 0.3s steps(4) both" }}>
        {children}
      </Panel>
    </>
  );
}
