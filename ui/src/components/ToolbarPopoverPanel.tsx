import type { Ref } from "react";
import { PopoverPanel, type PopoverPanelProps } from "@headlessui/react";

import { cx } from "@/cva.config";

type ToolbarPopoverPanelProps = Pick<PopoverPanelProps, "anchor" | "children"> & {
  className?: string;
  ref?: Ref<HTMLDivElement>;
};

export function ToolbarPopoverPanel({
  anchor = "bottom start",
  className = "flex w-[420px] flex-col",
  children,
  ref,
}: ToolbarPopoverPanelProps) {
  return (
    <PopoverPanel
      ref={ref}
      anchor={anchor}
      transition
      className={cx(
        "z-10 origin-top overflow-visible! outline-hidden",
        "transition duration-300 ease-out data-closed:opacity-0 motion-safe:data-closed:translate-y-8 motion-reduce:transition-none",
        className,
      )}
    >
      {children}
    </PopoverPanel>
  );
}
