import { Tabs } from "antd";
import { MultiEndpointsTab } from "./multi-endpoints-tab";
import { OpenPlatformTab } from "./open-platform-tab";
import { RadarsTab } from "./radars-tab";

/** Hooks 与策略雷达工作台：聚合策略雷达、多端点模板与开放平台凭据管理。 */
export function HooksPage() {
  return (
    <Tabs
      defaultActiveKey="radars"
      items={[
        { key: "radars", label: "策略雷达（动态选股池）", children: <RadarsTab /> },
        { key: "multi-endpoints", label: "多端点 & 模板", children: <MultiEndpointsTab /> },
        { key: "open-platform", label: "开放平台 AK/SK", children: <OpenPlatformTab /> },
      ]}
    />
  );
}
