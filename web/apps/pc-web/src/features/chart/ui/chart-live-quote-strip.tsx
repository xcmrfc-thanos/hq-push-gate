import { fmtPrice, fmtVol } from "@hq/shared";
import { PctText } from "@hq/web-core";
import { Space, Tag, Typography } from "antd";
import { memo } from "react";
import { useQuote } from "@/shared/api";

export interface ChartLiveQuoteStripProps {
  symbolKey: string;
  fallbackPrice?: number;
}

/**
 * 图表顶部实时行情条（独立 React.memo 子组件）：
 * 仅自身订阅 `useQuote(symbolKey)`，高频 tick 推送不触发父级 `ChartPage` 重渲染。
 */
export const ChartLiveQuoteStrip = memo(function ChartLiveQuoteStrip({
  symbolKey,
  fallbackPrice,
}: ChartLiveQuoteStripProps) {
  const quote = useQuote(symbolKey);
  const last = quote?.last ?? fallbackPrice;
  const amount =
    quote && Number.isFinite(quote.last) && Number.isFinite(quote.vol) ? quote.last * quote.vol : undefined;

  return (
    <Space
      wrap
      size={[16, 4]}
      align="center"
      aria-label="实时行情摘要"
      style={{
        marginBottom: 12,
        padding: "6px 12px",
        borderRadius: 6,
        background: "rgba(128, 128, 128, 0.06)",
        width: "100%",
      }}
    >
      <Space size={6}>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          最新价
        </Typography.Text>
        <Typography.Text strong className="num" style={{ fontSize: 16 }}>
          {last !== undefined ? fmtPrice(last) : "—"}
        </Typography.Text>
      </Space>
      <Space size={6}>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          涨跌幅
        </Typography.Text>
        <PctText value={quote?.pct} />
      </Space>
      <Space size={6}>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          成交量
        </Typography.Text>
        <Typography.Text className="num">{quote ? fmtVol(quote.vol) : "—"}</Typography.Text>
      </Space>
      <Space size={6}>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          成交额
        </Typography.Text>
        <Typography.Text className="num">{amount !== undefined ? fmtVol(amount) : "—"}</Typography.Text>
      </Space>
      <Tag style={{ marginInlineEnd: 0 }}>
        {quote ? `实时 ${new Date(quote.ts).toLocaleTimeString()}` : "等待实时推送"}
      </Tag>
    </Space>
  );
});
