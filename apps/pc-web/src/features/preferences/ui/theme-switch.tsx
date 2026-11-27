import { Switch } from "antd";
import { useThemeStore } from "../model/theme-store";

export function ThemeSwitch() {
  const mode = useThemeStore((s) => s.mode);
  const toggle = useThemeStore((s) => s.toggle);
  return (
    <Switch
      checked={mode === "dark"}
      checkedChildren="暗色"
      unCheckedChildren="亮色"
      onChange={toggle}
      aria-label="切换明暗主题"
    />
  );
}
