import { useMemo } from "react";

import { useSettingsStore } from "@/hooks/stores";
import { keyboards } from "@/keyboardLayouts";

export default function useKeyboardLayout() {
  const { keyboardLayout } = useSettingsStore();

  const keyboardOptions = useMemo(() => {
    return keyboards.map(keyboard => {
      return { label: keyboard.name, value: keyboard.isoCode };
    });
  }, []);

  const selectedKeyboard = useMemo(() => {
    return (
      keyboards.find(keyboard => keyboard.isoCode === keyboardLayout) ??
      keyboards.find(keyboard => keyboard.isoCode === "en-US")!
    );
  }, [keyboardLayout]);

  return { keyboardOptions, isoCode: selectedKeyboard.isoCode, selectedKeyboard };
}
