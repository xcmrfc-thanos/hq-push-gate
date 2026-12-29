import { Button, InputNumber, Segmented, Space, Typography } from "antd";
import { ALERT_DIRECTION_OPTIONS, type AlertDirection } from "../lib/price-lines";

export interface QuickAlertBarProps {
  direction: AlertDirection;
  onDirectionChange: (direction: AlertDirection) => void;
  currentPrice: number | undefined;
  draftPrice: number | null;
  onDraftPriceChange: (price: number | null) => void;
  submitting: boolean;
  onSubmitPrice: (price: number | null | undefined) => void;
  onPickCurrentPrice: () => void;
}

/** 图表底部快捷价格预警工具条（按当前价或点击图表取价一键创建）。 */
export function QuickAlertBar({
  direction,
  onDirectionChange,
  currentPrice,
  draftPrice,
  onDraftPriceChange,
  submitting,
  onSubmitPrice,
  onPickCurrentPrice,
}: QuickAlertBarProps) {
  const validCurrent = Number.isFinite(Number(currentPrice)) && Number(currentPrice) > 0;
  const validDraft = Number.isFinite(Number(draftPrice)) && Number(draftPrice) > 0;

  return (
    <Space wrap size={[8, 8]} align="center" style={{ marginTop: 12 }}>
      <Typography.Text type="secondary">快捷预警</Typography.Text>
      <Segmented
        aria-label="预警方向"
        value={direction}
        onChange={(v) => onDirectionChange(v as AlertDirection)}
        options={ALERT_DIRECTION_OPTIONS.map((o) => ({ value: o.value, label: o.label }))}
      />
      <Button loading={submitting} disabled={!validCurrent} onClick={() => onSubmitPrice(currentPrice)}>
        按当前价建预警
      </Button>
      <InputNumber
        aria-label="价格线价格"
        placeholder="点击图表或输入价格"
        value={draftPrice ?? undefined}
        onChange={(v) => onDraftPriceChange(typeof v === "number" ? v : null)}
        style={{ width: 150 }}
      />
      <Button loading={submitting} disabled={!validDraft} onClick={() => onSubmitPrice(draftPrice)}>
        按价格线建预警
      </Button>
      <Button size="small" disabled={!validCurrent} onClick={onPickCurrentPrice}>
        取当前价
      </Button>
    </Space>
  );
}
