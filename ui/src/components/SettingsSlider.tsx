import type { ComponentProps } from "react";

import { SettingsItem } from "@components/SettingsItem";
import { cx } from "@/cva.config";

type SettingsSliderProps = Omit<ComponentProps<"input">, "type" | "className"> & {
  id: string;
  title: string;
  description?: string;
  valueText: string;
  valueClassName?: string;
};

export function SettingsSlider({
  id,
  title,
  description,
  valueText,
  valueClassName,
  children,
  ...input
}: SettingsSliderProps) {
  return (
    <SettingsItem
      htmlFor={id}
      title={title}
      description={description}
      className="col-span-full min-w-0 flex-wrap gap-y-2"
    >
      <div className="flex items-center gap-3">
        <input
          {...input}
          id={id}
          type="range"
          className="h-2 w-40 min-w-0 cursor-pointer appearance-none rounded-lg bg-gray-200 accent-blue-600 disabled:cursor-default disabled:opacity-50 dark:bg-gray-700"
        />
        <output htmlFor={id} className={cx("shrink-0 text-sm tabular-nums", valueClassName)}>
          {valueText}
        </output>
        {children}
      </div>
    </SettingsItem>
  );
}
