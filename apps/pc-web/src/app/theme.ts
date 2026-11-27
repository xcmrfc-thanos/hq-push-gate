import { type ThemeConfig, theme } from "antd";
import type { ThemeMode } from "@/features/preferences";

/** 品牌主色（金融蓝）。涨跌色统一走 @hq/shared 的 MARKET_COLORS，不在这里重复定义。 */
const BRAND_PRIMARY = "#2563eb";

/** 全局主题令牌：品牌色 + 统一圆角 + 明暗两套算法。业务组件取色一律经 theme.useToken()。 */
export function themeConfig(mode: ThemeMode): ThemeConfig {
  const dark = mode === "dark";
  return {
    algorithm: dark ? theme.darkAlgorithm : theme.defaultAlgorithm,
    token: {
      colorPrimary: BRAND_PRIMARY,
      borderRadius: 8,
      fontSize: 14,
      colorBgLayout: dark ? "#0d1117" : "#f5f7fa",
      wireframe: false,
    },
    components: {
      Layout: {
        headerBg: dark ? "#11161d" : "#ffffff",
        siderBg: dark ? "#11161d" : "#001f45",
        bodyBg: dark ? "#0d1117" : "#f5f7fa",
      },
      Menu: { darkItemBg: "transparent", darkSubMenuItemBg: "transparent" },
      Card: { borderRadiusLG: 12 },
      Table: { headerBg: dark ? "#161c24" : "#fafbfc" },
    },
  };
}
