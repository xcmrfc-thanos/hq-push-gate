import { Button, InputNumber, Segmented, Space, Typography } from "antd";
import { memo } from "react";
import { useQuote } from "@/shared/api";
import { ALERT_DIRECTION_OPTIONS, type AlertDirection } from "../lib/price-lines";

export interface QuickAlertBarProps {
  symbolKey: string;
  fallbackPrice: number | undefined;
  direction: AlertDirection;
  onDirectionChange: (direction: AlertDirection) => void;
  draftPrice: number | null;
  onDraftPriceChange: (price: number | null) => void;
  submitting: boolean;
  onSubmitPrice: (price: number | null | undefined) => void;
  onPickPrice: (price: number) => void;
}

/** 图表底部快捷价格预警工具条（独立订阅最新价，避免 tick 重渲染图表页）。 */
export const QuickAlertBar = memo(function QuickAlertBar({
  symbolKey,
  fallbackPrice,
  direction,
  onDirectionChange,
  draftPrice,
  onDraftPriceChange,
  submitting,
  onSubmitPrice,
  onPickPrice,
}: QuickAlertBarProps) {
  const quote = useQuote(symbolKey);
  const currentPrice = quote?.last ?? fallbackPrice;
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
      <Button
        size="small"
        disabled={!validCurrent}
        onClick={() => {
          if (currentPrice !== undefined) onPickPrice(currentPrice);
        }}
      >
        取当前价
      </Button>
    </Space>
  );
});
