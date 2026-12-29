import type { AIFrequencyPreviewResp } from "@hq/shared";
import { Button, Input, Popup, Selector, Switch } from "antd-mobile";

const INTERVAL_OPTIONS = [
  { label: "每 30 秒", value: "30" },
  { label: "每 1 分钟", value: "60" },
  { label: "每 5 分钟", value: "300" },
  { label: "每 30 分钟", value: "1800" },
];

const CHANNEL_OPTIONS = [
  { label: "Webhook", value: "webhook" },
  { label: "飞书", value: "feishu" },
  { label: "钉钉", value: "dd" },
  { label: "企业微信", value: "wecom" },
  { label: "邮件", value: "email" },
];

interface SaveRadarPopupProps {
  visible: boolean;
  name: string;
  onNameChange: (v: string) => void;
  interval: string;
  onIntervalChange: (v: string) => void;
  channel: string;
  onChannelChange: (v: string) => void;
  tradingHoursOnly: boolean;
  onTradingHoursChange: (v: boolean) => void;
  previewFetching: boolean;
  previewError: boolean;
  previewData?: AIFrequencyPreviewResp;
  saving: boolean;
  onClose: () => void;
  onSave: () => void;
}

/** 保存策略雷达弹窗：展示近 30 天命中频次预览并配置扫描间隔、推送通道（含企业微信）与交易时段。 */
export function SaveRadarPopup({
  visible,
  name,
  onNameChange,
  interval,
  onIntervalChange,
  channel,
  onChannelChange,
  tradingHoursOnly,
  onTradingHoursChange,
  previewFetching,
  previewError,
  previewData,
  saving,
  onClose,
  onSave,
}: SaveRadarPopupProps) {
  return (
    <Popup
      visible={visible}
      onClose={onClose}
      onMaskClick={onClose}
      bodyStyle={{ borderTopLeftRadius: 12, borderTopRightRadius: 12, padding: 16 }}
    >
      <h3 style={{ marginTop: 0, marginBottom: 12 }}>保存为策略雷达</h3>
      <div
        style={{
          marginBottom: 12,
          padding: "8px 10px",
          background: "#f7f8fa",
          borderRadius: 8,
          fontSize: 12,
          color: "#555",
        }}
      >
        {previewFetching ? (
          "正在评估近 30 天命中频次…"
        ) : previewData ? (
          <>
            近 30 天日均命中 <strong>{previewData.avg_daily}</strong> 只（最高 {previewData.max_daily} / 最低{" "}
            {previewData.min_daily}）
            {previewData.note ? <div style={{ marginTop: 2, color: "#888" }}>{previewData.note}</div> : null}
          </>
        ) : previewError ? (
          "频次预览暂不可用"
        ) : (
          "打开后将评估近 30 天命中频次"
        )}
      </div>
      <div style={{ fontSize: 12, color: "#666", marginBottom: 4 }}>雷达名称</div>
      <Input value={name} onChange={onNameChange} maxLength={64} placeholder="如：主板均线多头放量雷达" />
      <div style={{ fontSize: 12, color: "#666", margin: "12px 0 4px" }}>全市场扫描间隔</div>
      <Selector
        options={INTERVAL_OPTIONS}
        value={[interval]}
        onChange={(v) => {
          const next = v[0];
          if (next) onIntervalChange(next);
        }}
      />
      <div style={{ fontSize: 12, color: "#666", margin: "12px 0 4px" }}>默认兜底通道</div>
      <Selector
        options={CHANNEL_OPTIONS}
        value={[channel]}
        onChange={(v) => {
          const next = v[0];
          if (next) onChannelChange(next);
        }}
      />
      <div style={{ display: "flex", alignItems: "center", gap: 8, margin: "14px 0" }}>
        <Switch
          checked={tradingHoursOnly}
          onChange={onTradingHoursChange}
          checkedText="仅交易时段"
          uncheckedText="仅交易时段"
        />
      </div>
      <div style={{ display: "flex", gap: 10 }}>
        <Button block onClick={onClose}>
          取消
        </Button>
        <Button block color="primary" loading={saving} onClick={onSave}>
          保存
        </Button>
      </div>
    </Popup>
  );
}
