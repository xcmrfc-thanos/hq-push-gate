import { DotLoading } from "antd-mobile";

export function RouteFallback() {
  return (
    <div style={{ display: "grid", placeItems: "center", minHeight: 200, color: "var(--adm-color-weak)" }}>
      <DotLoading />
    </div>
  );
}
