import { useLayoutEffect, type ReactNode } from "react";
import { Popover, PopoverButton } from "@headlessui/react";

import { cx } from "@/cva.config";
import { ButtonContent } from "@components/Button";
import { GridCard } from "@components/Card";
import { ToolbarPopoverPanel } from "@components/ToolbarPopoverPanel";
import { useUiStore } from "@hooks/stores";

// Follow the actual open state, not clicks or the panel's exit animation.
// The settings dialog and terminal control their own focus independently.
function PauseVideoFocus() {
  useLayoutEffect(() => {
    useUiStore.setState({ statusPopoverOpen: true });
    return () => useUiStore.setState({ statusPopoverOpen: false });
  }, []);
  return null;
}

// Focus the panel itself, never the first control (which may be ATX power).
// This keeps Esc and other keys local even before a field has been clicked.
function focusPanel(panel: HTMLDivElement | null) {
  panel?.focus({ preventScroll: true });
}

interface StatusPopoverProps {
  title: string;
  label: ReactNode;
  className?: string;
  panelClassName: string;
  children: ReactNode;
  size?: "XS" | "SM";
}

export function StatusPopover({
  title,
  label,
  className,
  panelClassName,
  children,
  size = "XS",
}: StatusPopoverProps) {
  return (
    <Popover
      className={className}
      onKeyDown={e => e.stopPropagation()}
      onKeyUp={e => e.stopPropagation()}
    >
      {({ open }) => (
        <>
          {open && <PauseVideoFocus />}
          <PopoverButton
            title={title}
            aria-label={title}
            className="group cursor-pointer outline-hidden"
          >
            <ButtonContent size={size} theme="light" text={label} />
          </PopoverButton>
          <ToolbarPopoverPanel
            ref={focusPanel}
            anchor={{ to: "bottom end", gap: 6, padding: 8 }}
            className={cx("grid grid-rows-[minmax(0,1fr)]", panelClassName)}
          >
            <GridCard>
              <div className="flex h-full flex-col overflow-y-auto overscroll-contain">
                {children}
              </div>
            </GridCard>
          </ToolbarPopoverPanel>
        </>
      )}
    </Popover>
  );
}
