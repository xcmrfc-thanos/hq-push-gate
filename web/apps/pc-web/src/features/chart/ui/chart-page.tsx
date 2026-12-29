import type { KlinePush } from "@hq/api-client";
import { type AlertRule, DEMO_SYMBOLS, joinSymbol, MARKET_COLORS, type QuotePush, splitSymbol } from "@hq/shared";
import { errorMessage, klineQuery, queryKeys, rulesQuery, useInvalidatingMutation } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Alert, Button, Card, Checkbox, Segmented, Select, Space, Spin, Tag, Typography, theme } from "antd";
import { type Chart, dispose, init, type KLineData } from "klinecharts";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useThemeMode } from "@/features/preferences";
import { api, realtime, useQuoteSubscription } from "@/shared/api";
import { DEFAULT_CHART_SYMBOL } from "@/shared/config";
import { useNotify } from "@/shared/ui/notify";
import { klineBarToData, MinuteBarAggregator } from "../lib/bar-aggregator";
import { chartStyles } from "../lib/chart-styles";
import {
  buildMAIndicator,
  buildSubIndicator,
  isSubIndicatorKey,
  MA_OPTIONS,
  normalizeMAPeriods,
  SUB_INDICATORS,
  type SubIndicatorKey,
} from "../lib/indicators";
import { CHART_PERIODS, type ChartPeriodKey, getChartPeriod } from "../lib/periods";
import {
  type AlertDirection,
  buildPriceAlertRule,
  extractPriceAlertLines,
  formatAlertPrice,
  PRICE_ALERT_OVERLAY_GROUP,
  type PriceAlertLine,
} from "../lib/price-lines";
import { useKlineStream } from "../model/use-kline-stream";
import { ChartLiveQuoteStrip } from "./chart-live-quote-strip";
import { QuickAlertBar } from "./quick-alert-bar";
import { SymbolScoreCard } from "./symbol-score-card";

const SYMBOL_OPTIONS = DEMO_SYMBOLS.map((s) => ({ value: joinSymbol("A_SHARE", s), label: s }));
/** 拖拽判定位移阈值（像素）：超过该位移视为拖动平移图表，不触发点击取价。 */
const DRAG_THRESHOLD_PX = 5;

function alertColor(direction: PriceAlertLine["direction"]): string {
  return direction === "above" || direction === "range_high" ? MARKET_COLORS.up : MARKET_COLORS.down;
}

function alertTagColor(direction: PriceAlertLine["direction"]): string {
  return direction === "above" || direction === "range_high" ? "red" : "green";
}

function roundClickedPrice(value: number): number {
  return Number(value.toFixed(value >= 1 ? 2 : 6));
}

/**
 * K 线页：历史首屏走 REST `/quote/kline`，实时增量由 WS store 直推聚合与单例 `subscribeKline` 闭合帧双重校准。
 * 顶部实时行情条与快捷预警栏拆分为独立 `React.memo` 子组件，高频 tick 不触发整页重渲染。
 */
export function ChartPage() {
  const [params, setParams] = useSearchParams();
  const symbolKey = params.get("symbol") ?? DEFAULT_CHART_SYMBOL;
  const { market, symbol: code } = splitSymbol(symbolKey);
  const notify = useNotify();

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

  const [maPeriods, setMaPeriods] = useState<number[]>([...MA_OPTIONS.map((o) => o.value)]);
  const [subIndicator, setSubIndicator] = useState<SubIndicatorKey>("VOL");
  const [alertDirection, setAlertDirection] = useState<AlertDirection>("above");
  const [draftPrice, setDraftPrice] = useState<number | null>(null);

  const rules = useQuery(rulesQuery(api));
  const activePriceLines = useMemo(() => extractPriceAlertLines(rules.data, market, code), [rules.data, market, code]);
  const createRule = useInvalidatingMutation((rule: AlertRule) => api.createRule(rule), [queryKeys.rules()]);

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

  useEffect(() => {
    if (!chart) return;
    chart.removeIndicator({ name: "MA", paneId: "candle_pane" });
    const indicator = buildMAIndicator(maPeriods);
    if (indicator) chart.createIndicator(indicator, false);
  }, [chart, maPeriods]);

  useEffect(() => {
    if (!chart) return;
    for (const option of SUB_INDICATORS) chart.removeIndicator({ name: option.value });
    chart.createIndicator(buildSubIndicator(subIndicator), false);
  }, [chart, subIndicator]);

  useEffect(() => {
    if (!chart) return;
    chart.removeOverlay({ groupId: PRICE_ALERT_OVERLAY_GROUP });
    for (const line of activePriceLines) {
      chart.createOverlay({
        name: "simpleTag",
        groupId: PRICE_ALERT_OVERLAY_GROUP,
        points: [{ value: line.price }],
        extendData: line.label,
        lock: true,
        styles: { line: { color: alertColor(line.direction), style: "dashed", size: 1, dashedValue: [6, 4] } },
      });
    }
  }, [chart, activePriceLines]);

  // 点击取价：记录按下坐标，位移超过阈值判定为拖拽/平移，忽略随后的 click。
  useEffect(() => {
    const el = containerRef.current;
    if (!chart || !el) return;
    let downPos: { x: number; y: number } | null = null;
    const onPointerDown = (event: PointerEvent | globalThis.MouseEvent) => {
      downPos = { x: event.clientX, y: event.clientY };
    };
    const onClick = (event: globalThis.MouseEvent) => {
      const start = downPos;
      downPos = null;
      if (start && Math.hypot(event.clientX - start.x, event.clientY - start.y) > DRAG_THRESHOLD_PX) return;
      const rect = el.getBoundingClientRect();
      const point = chart.convertFromPixel([{ x: event.clientX - rect.left, y: event.clientY - rect.top }]);
      const picked = Array.isArray(point) ? point[0] : point;
      const value = Number(picked?.value);
      if (Number.isFinite(value) && value > 0) setDraftPrice(roundClickedPrice(value));
    };
    el.addEventListener("pointerdown", onPointerDown);
    el.addEventListener("mousedown", onPointerDown);
    el.addEventListener("click", onClick);
    return () => {
      el.removeEventListener("pointerdown", onPointerDown);
      el.removeEventListener("mousedown", onPointerDown);
      el.removeEventListener("click", onClick);
    };
  }, [chart]);

  useEffect(() => {
    if (!chart) return;
    chart.setPeriod(period.klinePeriod);
    aggregator.reset();
    chart.resetData();
  }, [chart, period, aggregator]);

  const history = useQuery(klineQuery(api, market, code, period.minutes));

  useEffect(() => {
    aggregator.reset();
    chart?.setSymbol({ ticker: symbolKey });
  }, [chart, aggregator, symbolKey]);

  useEffect(() => {
    if (!chart || !history.data) return;
    aggregator.seed(history.data.map(klineBarToData));
    chart.resetData();
  }, [chart, aggregator, history.data]);

  const subscription = useMemo(() => [symbolKey], [symbolKey]);
  useQuoteSubscription(subscription);
  // 仅取布尔存在标记供 Spin 判断（最多翻转一次），避免每次 tick 引发整页重渲染
  const hasLiveQuote = realtime.store((s) => Boolean(s.quotes[symbolKey]));

  // 高频 tick 直推 klinecharts 命令式回调，绕过 React 重渲染
  useEffect(() => {
    const pushQuote = (quote: QuotePush | undefined) => {
      if (!quote) return;
      const bar = aggregator.apply(quote);
      if (bar) barCallback.current?.(bar);
    };
    pushQuote(realtime.store.getState().quotes[symbolKey]);
    return realtime.store.subscribe((state, prev) => {
      const next = state.quotes[symbolKey];
      if (next && next !== prev.quotes[symbolKey]) pushQuote(next);
    });
  }, [aggregator, symbolKey]);

  const handleClosedKline = useCallback(
    (kline: KlinePush) => {
      const { bar, isLatest } = aggregator.applyKline(kline);
      if (isLatest) barCallback.current?.(bar);
      else chart?.resetData();
    },
    [aggregator, chart],
  );
  useKlineStream(symbolKey, periodKey, period.minutes, handleClosedKline);

  const waiting = history.isPending || (history.data?.length === 0 && !hasLiveQuote);
  const lastHistoryClose = history.data?.length ? history.data[history.data.length - 1]?.c : undefined;

  const submitRule = useCallback(
    (price: number | null | undefined) => {
      const value = Number(price);
      if (!Number.isFinite(value) || value <= 0) {
        notify.warning("请输入有效的预警价格");
        return;
      }
      createRule.mutate(buildPriceAlertRule({ market, symbol: code, direction: alertDirection, price: value }), {
        onSuccess: () =>
          notify.success(
            `已创建${alertDirection === "above" ? "价格高于" : "价格低于"} ${formatAlertPrice(value)} 预警`,
          ),
        onError: (e) => notify.error(e),
      });
    },
    [alertDirection, code, createRule, market, notify],
  );

  const handlePickPrice = useCallback((price: number) => {
    setDraftPrice(roundClickedPrice(price));
  }, []);

  return (
    <Space orientation="vertical" size="middle" style={{ width: "100%" }}>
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
        <ChartLiveQuoteStrip symbolKey={symbolKey} fallbackPrice={lastHistoryClose} />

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

        <Space wrap size={[16, 8]} style={{ marginBottom: 12 }}>
          <Space size={6} wrap>
            <Typography.Text type="secondary">均线</Typography.Text>
            <Checkbox.Group
              aria-label="主图均线"
              options={MA_OPTIONS.map((o) => ({ value: o.value, label: o.label }))}
              value={maPeriods}
              onChange={(vals) => setMaPeriods(normalizeMAPeriods(vals as number[]))}
            />
          </Space>
          <Space size={6} wrap>
            <Typography.Text type="secondary">副图</Typography.Text>
            <Segmented
              aria-label="副图指标"
              value={subIndicator}
              onChange={(v) => {
                if (isSubIndicatorKey(v)) setSubIndicator(v);
              }}
              options={SUB_INDICATORS.map((o) => ({ value: o.value, label: o.label }))}
            />
          </Space>
        </Space>

        <Space wrap size={[8, 8]} style={{ marginBottom: 12 }} align="center">
          <Typography.Text type="secondary">活跃价格预警</Typography.Text>
          {activePriceLines.length === 0 ? (
            <Typography.Text type="secondary">暂无</Typography.Text>
          ) : (
            activePriceLines.map((line) => (
              <Tag key={line.id} color={alertTagColor(line.direction)}>
                {line.label}
              </Tag>
            ))
          )}
        </Space>

        <Spin spinning={waiting} description="加载K线（历史 + 实时聚合）…" size="large">
          <div ref={containerRef} title="点击图表可取价格线" style={{ height: 480, cursor: "crosshair" }} />
        </Spin>

        <QuickAlertBar
          symbolKey={symbolKey}
          fallbackPrice={lastHistoryClose}
          direction={alertDirection}
          onDirectionChange={setAlertDirection}
          draftPrice={draftPrice}
          onDraftPriceChange={setDraftPrice}
          submitting={createRule.isPending}
          onSubmitPrice={submitRule}
          onPickPrice={handlePickPrice}
        />
      </Card>

      <SymbolScoreCard market={market} symbol={code} />
    </Space>
  );
}
