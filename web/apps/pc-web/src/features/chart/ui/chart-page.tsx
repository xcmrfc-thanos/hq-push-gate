import { DEMO_SYMBOLS, joinSymbol, splitSymbol } from "@hq/shared";
import { errorMessage, klineQuery } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Alert, Button, Card, Segmented, Select, Space, Spin, Typography, theme } from "antd";
import { type Chart, dispose, init, type KLineData } from "klinecharts";
import { useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useThemeMode } from "@/features/preferences";
import { api, useQuote, useQuoteSubscription } from "@/shared/api";
import { DEFAULT_CHART_SYMBOL } from "@/shared/config";
import { klineBarToData, MinuteBarAggregator } from "../lib/bar-aggregator";
import { chartStyles } from "../lib/chart-styles";
import { CHART_PERIODS, type ChartPeriodKey, getChartPeriod } from "../lib/periods";

const SYMBOL_OPTIONS = DEMO_SYMBOLS.map((s) => ({ value: joinSymbol("A_SHARE", s), label: s }));

/**
 * K线页：历史首屏走 /quote/kline（按所选周期取历史），实时增量由 WS 行情在客户端按周期聚合。
 * 标的以 URL ?symbol= 为唯一来源（从行情/选股页跳转、刷新、分享链接一致）。
 * klinecharts v10 需 setPeriod + setSymbol + setDataLoader 齐备才会 getBars。
 */
export function ChartPage() {
  const [params, setParams] = useSearchParams();
  const symbolKey = params.get("symbol") ?? DEFAULT_CHART_SYMBOL;
  const { market, symbol: code } = splitSymbol(symbolKey);

  const containerRef = useRef<HTMLDivElement>(null);
  const [chart, setChart] = useState<Chart | null>(null);
  const [periodKey, setPeriodKey] = useState<ChartPeriodKey>("1m");
  const period = getChartPeriod(periodKey);
  const aggregator = useMemo(() => new MinuteBarAggregator(500, period.minutes * 60_000), [period.minutes]);
  const aggregatorRef = useRef(aggregator);
  aggregatorRef.current = aggregator;
  const barCallback = useRef<((bar: KLineData) => void) | null>(null);
  const mode = useThemeMode();
  const { token } = theme.useToken();

  // 图表实例：挂载一次；数据源读当前周期聚合器，subscribeBar 回调供实时增量推送
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;
    const c = init(el);
    if (!c) return;
    c.setDataLoader({
      getBars: ({ callback }) => callback(aggregatorRef.current?.snapshot() ?? [], false),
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
  }, []);

  useEffect(() => {
    chart?.setStyles(chartStyles(mode === "dark", token.colorPrimary));
  }, [chart, mode, token.colorPrimary]);

  // 周期切换：同步图表周期并清空旧周期聚合数据，等待新周期历史到达
  useEffect(() => {
    if (!chart) return;
    chart.setPeriod(period.klinePeriod);
    aggregator.reset();
    chart.resetData();
  }, [chart, period, aggregator]);

  // 历史：按标的 + 周期缓存的查询（切换标的/周期不会被旧请求的晚到响应覆盖）
  const history = useQuery(klineQuery(api, market, code, period.minutes));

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
      title={
        <Typography.Text strong>
          {code} · {period.label}（历史 + 实时）
        </Typography.Text>
      }
      extra={
        <Space wrap>
          <Segmented
            aria-label="K线周期"
            value={periodKey}
            onChange={(v) => setPeriodKey(v as ChartPeriodKey)}
            options={CHART_PERIODS.map((p) => ({ value: p.key, label: p.label }))}
          />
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
        </Space>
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
