import { DEMO_SYMBOLS, fmtPrice, joinSymbol, type KlineBar, MARKET_COLORS, splitSymbol } from "@hq/shared";
import { errorMessage, klineQuery, PctText } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Button, ErrorBlock, Selector } from "antd-mobile";
import { useMemo, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { api, useQuoteSubscription, useQuotes } from "@/shared/api";
import { SymbolScoreCard } from "@/shared/ui/score-summary";

const PERIODS = [
  { label: "1分", value: 1 },
  { label: "5分", value: 5 },
  { label: "15分", value: 15 },
  { label: "30分", value: 30 },
  { label: "60分", value: 60 },
  { label: "日K", value: 1440 },
];

const CHART_WIDTH = 360;
const CHART_HEIGHT = 200;
const CHART_PADDING = 8;

function KlineChart({ bars }: { bars: KlineBar[] }) {
  const visible = bars.slice(-60);
  if (visible.length === 0) return <div className="empty-hint">暂无K线数据</div>;
  const highs = visible.map((b) => b.h);
  const lows = visible.map((b) => b.l);
  const max = Math.max(...highs);
  const min = Math.min(...lows);
  const span = max - min || 1;
  const step = (CHART_WIDTH - CHART_PADDING * 2) / visible.length;
  const bodyWidth = Math.max(1, Math.min(8, step * 0.6));
  const yOf = (v: number) => CHART_PADDING + ((max - v) / span) * (CHART_HEIGHT - CHART_PADDING * 2);

  return (
    <svg
      data-testid="kline-chart"
      role="img"
      aria-label="K线图"
      viewBox={`0 0 ${CHART_WIDTH} ${CHART_HEIGHT}`}
      style={{ width: "100%", height: 220, display: "block", background: "#fff", borderRadius: 8 }}
    >
      {visible.map((bar, index) => {
        const x = CHART_PADDING + step * (index + 0.5);
        const up = bar.c >= bar.o;
        const color = up ? MARKET_COLORS.up : MARKET_COLORS.down;
        const top = yOf(Math.max(bar.o, bar.c));
        const bottom = yOf(Math.min(bar.o, bar.c));
        const bodyHeight = Math.max(1, bottom - top);
        return (
          <g key={bar.t}>
            <line x1={x} x2={x} y1={yOf(bar.h)} y2={yOf(bar.l)} stroke={color} strokeWidth={1} />
            <rect x={x - bodyWidth / 2} y={top} width={bodyWidth} height={bodyHeight} fill={color} />
          </g>
        );
      })}
    </svg>
  );
}

/** 轻量 K 线：点击行情卡片进入，多周期切换；无第三方图表依赖，仅渲染蜡烛 SVG。 */
export function KlinePage() {
  const nav = useNavigate();
  const [params] = useSearchParams();
  const [period, setPeriod] = useState(1);
  const rawKey = params.get("symbol") ?? joinSymbol("A_SHARE", DEMO_SYMBOLS[0] ?? "600000");
  const parsed = splitSymbol(rawKey);
  const market = parsed.market || "A_SHARE";
  const symbol = parsed.symbol;
  const symbolKey = joinSymbol(market, symbol);
  const subscription = useMemo(() => [symbolKey], [symbolKey]);
  useQuoteSubscription(subscription);
  const quotes = useQuotes(subscription);
  const quote = quotes[0];

  const history = useQuery(klineQuery(api, market, symbol, period, 120));
  const bars = history.data ?? [];
  const latest = bars[bars.length - 1];

  return (
    <div className="fade-in" style={{ padding: 12 }}>
      <div style={{ display: "flex", alignItems: "center", gap: 8, marginBottom: 10 }}>
        <button type="button" className="link-button" onClick={() => nav("/quotes")}>
          ← 返回行情
        </button>
        <strong>{symbol}</strong>
        <span className="num" style={{ fontWeight: 600 }}>
          {quote ? fmtPrice(quote.last) : latest ? fmtPrice(latest.c) : "—"}
        </span>
        <PctText value={quote?.pct} />
      </div>

      <div style={{ marginBottom: 10 }}>
        <Selector
          options={PERIODS}
          columns={3}
          value={[period]}
          onChange={(values) => {
            const next = values[0];
            if (typeof next === "number") setPeriod(next);
          }}
        />
      </div>

      <div data-kline-period={period} data-kline-symbol={symbolKey}>
        {history.isError && (
          <ErrorBlock status="default" title={`K线加载失败：${errorMessage(history.error)}`} description="">
            <Button color="primary" size="small" onClick={() => void history.refetch()}>
              重试
            </Button>
          </ErrorBlock>
        )}
        {history.isPending && <div className="empty-hint">加载K线中…</div>}
        {history.isSuccess && <KlineChart bars={bars} />}
        {history.isSuccess && bars.length > 0 && (
          <div style={{ fontSize: 12, color: "#666", marginTop: 6, textAlign: "center" }}>
            {PERIODS.find((p) => p.value === period)?.label ?? `${period}分`} · 共 {bars.length} 根 · 最新{" "}
            {latest ? fmtPrice(latest.c) : "—"}
          </div>
        )}
      </div>

      <SymbolScoreCard market={market} symbol={symbol} />
    </div>
  );
}
