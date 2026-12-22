import { Spin } from "antd";

export function RouteFallback() {
  return (
    <div style={{ display: "grid", placeItems: "center", minHeight: 240 }}>
      <Spin />
    </div>
  );
}
