import { type AIScreenSymbol, fmtVol, SCORE_DISCLAIMER, type ScoreDimension, type ScoreWeights } from "@hq/shared";
import { Button, Col, Divider, Row, Slider, Space, Tag, Typography } from "antd";
import { memo, useMemo } from "react";
import { normalizedWeightShare, rowWeightedScore, SCREENER_BEHAVIOR_NOTE } from "../lib/score-ranking";

const DIMENSIONS: ReadonlyArray<{
  key: ScoreDimension;
  label: string;
  field: "score_fundamental" | "score_capital" | "score_news" | "score_behavior";
}> = [
  { key: "fundamental", label: "基本面", field: "score_fundamental" },
  { key: "capital", label: "资金面", field: "score_capital" },
  { key: "news", label: "消息面", field: "score_news" },
  { key: "behavior", label: "历史股性", field: "score_behavior" },
];

export interface ScoreWeightsBarProps {
  weights: ScoreWeights;
  customActive: boolean;
  onChange: (next: ScoreWeights) => void;
  onReset: () => void;
}

/** 选股结果自定义权重调节条：拖动滑块基于 computeWeightedScore 实时客户端重排。 */
export const ScoreWeightsBar = memo(function ScoreWeightsBar({
  weights,
  customActive,
  onChange,
  onReset,
}: ScoreWeightsBarProps) {
  const shares = useMemo(() => normalizedWeightShare(weights), [weights]);

  return (
    <div
      style={{
        marginBottom: 12,
        padding: "10px 12px",
        borderRadius: 6,
        background: "rgba(128, 128, 128, 0.05)",
      }}
    >
      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", flexWrap: "wrap", gap: 8 }}>
        <Space size={8} wrap>
          <Typography.Text strong style={{ fontSize: 13 }}>
            四维客观参考权重
          </Typography.Text>
          {customActive && (
            <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>
              已按自定义权重实时重排
            </Tag>
          )}
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            历史股性：{SCREENER_BEHAVIOR_NOTE}
          </Typography.Text>
        </Space>
        {customActive && (
          <Button size="small" onClick={onReset}>
            恢复等权
          </Button>
        )}
      </div>

      <Row gutter={[16, 4]} style={{ marginTop: 8 }}>
        {DIMENSIONS.map((dim) => (
          <Col key={dim.key} xs={12} md={6}>
            <div style={{ display: "flex", justifyContent: "space-between", fontSize: 12 }}>
              <Typography.Text type="secondary">{dim.label}</Typography.Text>
              <Typography.Text className="num">{shares[dim.key]}%</Typography.Text>
            </div>
            <Slider
              min={0}
              max={100}
              step={5}
              value={weights[dim.key]}
              ariaLabelForHandle={`${dim.label}权重`}
              onChange={(val) => onChange({ ...weights, [dim.key]: val })}
              styles={{ root: { margin: "4px 0 2px" } }}
            />
          </Col>
        ))}
      </Row>
    </div>
  );
});

export interface ScoreDetailPopoverProps {
  row: AIScreenSymbol;
  weights: ScoreWeights;
  onOpenChart: () => void;
}

function fmtNum(v: number | null | undefined, digits = 2, suffix = ""): string {
  return typeof v === "number" && Number.isFinite(v) ? `${v.toFixed(digits)}${suffix}` : "—";
}

function fmtMoney(v: number | null | undefined): string {
  if (typeof v !== "number" || !Number.isFinite(v)) return "—";
  const sign = v < 0 ? "-" : "";
  return `${sign}${fmtVol(Math.abs(v))}元`;
}

/** 单票四维客观评分透明因子浮层：展示 4 维分值、原始客观指标与跳转完整画像入口。 */
export function ScoreDetailPopover({ row, weights, onOpenChart }: ScoreDetailPopoverProps) {
  const total = rowWeightedScore(row, weights);
  const shares = normalizedWeightShare(weights);

  return (
    <div style={{ width: 320 }}>
      <Space orientation="vertical" size={8} style={{ width: "100%" }}>
        <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
          <Typography.Text strong>
            {row.symbol} {row.name ?? ""}
          </Typography.Text>
          <Tag color="blue" style={{ marginInlineEnd: 0 }}>
            综合参考分 {total !== undefined ? total.toFixed(2) : "—"}
          </Tag>
        </div>

        <Row gutter={[8, 4]}>
          {DIMENSIONS.map((dim) => {
            const val = row[dim.field];
            return (
              <Col key={dim.key} span={12}>
                <Space size={4}>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    {dim.label}({shares[dim.key]}%)
                  </Typography.Text>
                  <Typography.Text strong className="num" style={{ fontSize: 12 }}>
                    {fmtNum(val, 1)}
                  </Typography.Text>
                </Space>
              </Col>
            );
          })}
        </Row>

        <Divider style={{ margin: "4px 0" }} />

        <Typography.Text strong style={{ fontSize: 12 }}>
          透明原始统计因子
        </Typography.Text>
        <Row gutter={[8, 4]} style={{ fontSize: 12 }}>
          <Col span={12}>PE(TTM)：{fmtNum(row.pe_ttm)}</Col>
          <Col span={12}>PB：{fmtNum(row.pb)}</Col>
          <Col span={12}>ROE：{fmtNum(row.roe, 2, "%")}</Col>
          <Col span={12}>总市值：{fmtMoney(row.market_cap)}</Col>
          <Col span={12}>主力净流入：{fmtMoney(row.main_net_inflow)}</Col>
          <Col span={12}>净流入占比：{fmtNum(row.main_inflow_pct, 2, "%")}</Col>
          <Col span={12}>换手率：{fmtNum(row.turnover_rate, 2, "%")}</Col>
          <Col span={12}>
            量比 / 5日：{fmtNum(row.volume_ratio)} / {fmtNum(row.vol_ratio_5d)}
          </Col>
          <Col span={12}>振幅：{fmtNum(row.amplitude, 2, "%")}</Col>
          <Col span={12}>
            RSI14 / 连涨：{fmtNum(row.rsi14, 1)} / {row.consec_up_days ?? "—"}
          </Col>
        </Row>

        <Typography.Text type="secondary" style={{ fontSize: 11 }}>
          历史股性：{SCREENER_BEHAVIOR_NOTE}
        </Typography.Text>
        <Typography.Text type="secondary" style={{ fontSize: 11 }}>
          {SCORE_DISCLAIMER}
        </Typography.Text>

        <Button size="small" type="link" style={{ paddingInline: 0 }} onClick={onOpenChart}>
          前往图表查看完整四维客观画像与30日走势 →
        </Button>
      </Space>
    </div>
  );
}
