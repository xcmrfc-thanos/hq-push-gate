import { DEMO_SYMBOLS, joinSymbol, splitSymbol } from "@hq/shared";
import { errorMessage, klineQuery } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Alert, Button, Card, Select, Spin, Typography, theme } from "antd";
import { type Chart, dispose, init, type KLineData } from "klinecharts";
import { useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useThemeMode } from "@/features/preferences";
import { api, useQuote, useQuoteSubscription } from "@/shared/api";
import { DEFAULT_CHART_SYMBOL } from "@/shared/config";
import { klineBarToData, MinuteBarAggregator } from "../lib/bar-aggregator";
import { chartStyles } from "../lib/chart-styles";

const PERIOD = { type: "minute", span: 1 } as const;
const SYMBOL_OPTIONS = DEMO_SYMBOLS.map((s) => ({ value: joinSymbol("A_SHARE", s), label: s }));

/**
 * K线页：历史首屏走 /quote/kline（1m 基期），实时增量由 WS 行情在客户端聚合为 1m bar。
 * 标的以 URL ?symbol= 为唯一来源（从行情/选股页跳转、刷新、分享链接一致）。
 * klinecharts v10 需 setPeriod + setSymbol + setDataLoader 齐备才会 getBars。
 */
export function ChartPage() {
  const [params, setParams] = useSearchParams();
  const symbolKey = params.get("symbol") ?? DEFAULT_CHART_SYMBOL;
  const { market, symbol: code } = splitSymbol(symbolKey);

  const containerRef = useRef<HTMLDivElement>(null);
  const [chart, setChart] = useState<Chart | null>(null);
  const aggregator = useMemo(() => new MinuteBarAggregator(), []);
  const barCallback = useRef<((bar: KLineData) => void) | null>(null);
  const mode = useThemeMode();
  const { token } = theme.useToken();

  // 图表实例：挂载一次；数据源读聚合器，subscribeBar 回调供实时增量推送
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const c = init(el);
    if (!c) return;
    c.setPeriod(PERIOD);
    c.setDataLoader({
      getBars: ({ callback }) => callback(aggregator.snapshot(), false),
      subscribeBar: ({ callback }) => {
        barCallback.current = callback;
      },
      unsubscribeBar: () => {
        barCallback.current = null;
      },
    });
    setChart(c);
    return () => {
      barCallback.current = null;
      dispose(el);
      setChart(null);
    };
  }, [aggregator]);

  useEffect(() => {
    chart?.setStyles(chartStyles(mode === "dark", token.colorPrimary));
  }, [chart, mode, token.colorPrimary]);

  // 历史：按标的缓存的查询（切换标的不会被旧请求的晚到响应覆盖）
  const history = useQuery(klineQuery(api, market, code, PERIOD.span));

  // 切换标的：清空聚合器（含累计量基准）并立即重置图表，避免新标的 tick 画到旧序列上
  useEffect(() => {
    aggregator.reset();
    chart?.setSymbol({ ticker: symbolKey });
  }, [chart, aggregator, symbolKey]);

  // 历史到达：播种并让图表重新 getBars
  useEffect(() => {
    if (!chart || !history.data) return;
    aggregator.seed(history.data.map(klineBarToData));
    chart.resetData();
  }, [chart, aggregator, history.data]);

  // 实时：仅订阅当前标的的行情（细粒度，其它标的 tick 不触发本组件渲染）
  const subscription = useMemo(() => [symbolKey], [symbolKey]);
  useQuoteSubscription(subscription);
  const quote = useQuote(symbolKey);
  useEffect(() => {
    if (!quote) return;
    const bar = aggregator.apply(quote);
    if (bar) barCallback.current?.(bar);
  }, [aggregator, quote]);

  const waiting = history.isPending || (history.data?.length === 0 && !quote);

  return (
    <Card
      title={<Typography.Text strong>{code} · 1分钟（历史 + 实时）</Typography.Text>}
      extra={
        <Select
          style={{ width: 140 }}
          value={symbolKey}
          onChange={(v) => setParams({ symbol: v })}
          options={
            SYMBOL_OPTIONS.some((o) => o.value === symbolKey)
              ? SYMBOL_OPTIONS
              : [{ value: symbolKey, label: code }, ...SYMBOL_OPTIONS]
          }
          aria-label="选择标的"
        />
      }
    >
      {history.isError && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          title={`历史K线加载失败：${errorMessage(history.error)}，实时数据仍会继续聚合`}
          action={
            <Button size="small" onClick={() => void history.refetch()}>
              重试
            </Button>
          }
        />
      )}
      <Spin spinning={waiting} description="加载K线（历史 + 实时聚合）…" size="large">
        <div ref={containerRef} style={{ height: 480 }} />
      </Spin>
    </Card>
  );
}
