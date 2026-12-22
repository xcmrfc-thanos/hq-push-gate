import { type AlertRule, DEMO_SYMBOLS, joinSymbol, MARKET_COLORS, splitSymbol } from "@hq/shared";
import { errorMessage, klineQuery, queryKeys, rulesQuery, useInvalidatingMutation } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import {
  Alert,
  Button,
  Card,
  Checkbox,
  InputNumber,
  Segmented,
  Select,
  Space,
  Spin,
  Tag,
  Typography,
  theme,
} from "antd";
import { type Chart, dispose, init, type KLineData } from "klinecharts";
import { useEffect, useMemo, useRef, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { useThemeMode } from "@/features/preferences";
import { api, useQuote, useQuoteSubscription } from "@/shared/api";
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
  ALERT_DIRECTION_OPTIONS,
  type AlertDirection,
  buildPriceAlertRule,
  extractPriceAlertLines,
  formatAlertPrice,
  PRICE_ALERT_OVERLAY_GROUP,
  type PriceAlertLine,
} from "../lib/price-lines";

const SYMBOL_OPTIONS = DEMO_SYMBOLS.map((s) => ({ value: joinSymbol("A_SHARE", s), label: s }));

function alertColor(direction: PriceAlertLine["direction"]): string {
  switch (direction) {
    case "above":
    case "range_high":
      return MARKET_COLORS.up;
    case "below":
    case "range_low":
      return MARKET_COLORS.down;
  }
}

function alertTagColor(direction: PriceAlertLine["direction"]): string {
  switch (direction) {
    case "above":
    case "range_high":
      return "red";
    case "below":
    case "range_low":
      return "green";
  }
}

/** 点击图表取价：按当前 y 像素反算价格（分位精度随价位自适应）。 */
function roundClickedPrice(value: number): number {
  return Number(value.toFixed(value >= 1 ? 2 : 6));
}

/**
 * K线页：历史首屏走 /quote/kline（按所选周期取历史），实时增量由 WS 行情在客户端按周期聚合。
 * 标的以 URL ?symbol= 为唯一来源（从行情/选股页跳转、刷新、分享链接一致）。
 * klinecharts v10 需 setPeriod + setSymbol + setDataLoader 齐备才会 getBars。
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

  // 主图均线开关：按勾选的 MA 周期重建主图 MA 指标（全部关闭时仅移除）。
  useEffect(() => {
    if (!chart) return;
    chart.removeIndicator({ name: "MA", paneId: "candle_pane" });
    const indicator = buildMAIndicator(maPeriods);
    if (indicator) chart.createIndicator(indicator, false);
  }, [chart, maPeriods]);

  // 副图指标切换：成交量 / MACD / RSI 单选，移除旧副图后新建独立副图。
  useEffect(() => {
    if (!chart) return;
    for (const option of SUB_INDICATORS) chart.removeIndicator({ name: option.value });
    chart.createIndicator(buildSubIndicator(subIndicator), false);
  }, [chart, subIndicator]);

  // 活跃价格类预警 → 主图水平参考线（按 groupId 精确重建，标注阈值与方向）。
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
        styles: {
          line: {
            color: alertColor(line.direction),
            style: "dashed",
            size: 1,
            dashedValue: [6, 4],
          },
        },
      });
    }
  }, [chart, activePriceLines]);

  // 点图快捷设预警：点击 K 线容器按 y 像素反算价格，回填快捷预警价格线输入框。
  useEffect(() => {
    const el = containerRef.current;
    if (!chart || !el) return;
    const onClick = (event: globalThis.MouseEvent) => {
      const rect = el.getBoundingClientRect();
      const point = chart.convertFromPixel([{ x: event.clientX - rect.left, y: event.clientY - rect.top }]);
      const picked = Array.isArray(point) ? point[0] : point;
      const value = Number(picked?.value);
      if (Number.isFinite(value) && value > 0) {
        setDraftPrice(roundClickedPrice(value));
      }
    };
    el.addEventListener("click", onClick);
    return () => el.removeEventListener("click", onClick);
  }, [chart]);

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
  const lastHistoryClose = history.data?.length ? history.data[history.data.length - 1]?.c : undefined;
  const currentPrice = quote?.last ?? lastHistoryClose;

  const submitRule = (price: number | null | undefined) => {
    const value = Number(price);
    if (!Number.isFinite(value) || value <= 0) {
      notify.warning("请输入有效的预警价格");
      return;
    }
    createRule.mutate(buildPriceAlertRule({ market, symbol: code, direction: alertDirection, price: value }), {
      onSuccess: () =>
        notify.success(`已创建${alertDirection === "above" ? "价格高于" : "价格低于"} ${formatAlertPrice(value)} 预警`),
      onError: (e) => notify.error(e),
    });
  };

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

      <Space wrap size={[8, 8]} align="center" style={{ marginTop: 12 }}>
        <Typography.Text type="secondary">快捷预警</Typography.Text>
        <Segmented
          aria-label="预警方向"
          value={alertDirection}
          onChange={(v) => setAlertDirection(v as AlertDirection)}
          options={ALERT_DIRECTION_OPTIONS.map((o) => ({ value: o.value, label: o.label }))}
        />
        <Button
          loading={createRule.isPending}
          disabled={!Number.isFinite(Number(currentPrice)) || Number(currentPrice) <= 0}
          onClick={() => submitRule(currentPrice)}
        >
          按当前价建预警
        </Button>
        <InputNumber
          aria-label="价格线价格"
          placeholder="点击图表或输入价格"
          value={draftPrice ?? undefined}
          onChange={(v) => setDraftPrice(typeof v === "number" ? v : null)}
          style={{ width: 150 }}
        />
        <Button
          loading={createRule.isPending}
          disabled={!Number.isFinite(Number(draftPrice)) || Number(draftPrice) <= 0}
          onClick={() => submitRule(draftPrice)}
        >
          按价格线建预警
        </Button>
        <Button
          size="small"
          disabled={!Number.isFinite(Number(currentPrice)) || Number(currentPrice) <= 0}
          onClick={() => setDraftPrice(roundClickedPrice(Number(currentPrice)))}
        >
          取当前价
        </Button>
      </Space>
    </Card>
  );
}
