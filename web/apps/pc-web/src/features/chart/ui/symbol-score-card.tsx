import {
  computeWeightedScore,
  DEFAULT_SCORE_WEIGHTS,
  SCORE_DISCLAIMER,
  type ScoreDimension,
  type ScoreWeights,
} from "@hq/shared";
import { useQuery } from "@tanstack/react-query";
import { Button, Card, Col, Empty, Progress, Row, Slider, Space, Spin, Tabs, Tag, Typography } from "antd";
import { memo, useMemo, useState } from "react";
import { api } from "@/shared/api";
import {
  BEHAVIOR_NEUTRAL_NOTE,
  buildSparklineGeometry,
  extractDimensionFactors,
  normalizeWeightPercents,
  SCORE_DIMENSIONS,
} from "../lib/score-factors";

export interface SymbolScoreCardProps {
  market: string;
  symbol: string;
}

const HISTORY_DAYS = 30;
const SPARKLINE_WIDTH = 340;
const SPARKLINE_HEIGHT = 76;

/**
 * 图表页「四维客观画像」卡片：
 * - 拉取 `api.aiGetSymbolScore(market, symbol, 30)` 展示 4 维客观分值条、截面分位明细、30日走势图与自定义权重滑块；
 * - 严格零指导性话术合规：明确标注「历史股性」中性定义与底部免责声明。
 */
export const SymbolScoreCard = memo(function SymbolScoreCard({ market, symbol }: SymbolScoreCardProps) {
  const [weights, setWeights] = useState<ScoreWeights>({ ...DEFAULT_SCORE_WEIGHTS });

  const scoreQuery = useQuery({
    queryKey: ["ai", "symbol-score", market, symbol, HISTORY_DAYS],
    queryFn: ({ signal }) => api.aiGetSymbolScore(market, symbol, HISTORY_DAYS, { signal }),
    enabled: Boolean(market && symbol),
    retry: false,
    staleTime: 5 * 60_000,
  });

  const score = scoreQuery.data;
  const weightedTotal = useMemo(() => (score ? computeWeightedScore(score, weights) : null), [score, weights]);
  const weightPercents = useMemo(() => normalizeWeightPercents(weights), [weights]);
  const parsedFactors = useMemo(() => extractDimensionFactors(score?.factors), [score?.factors]);
  const sparkline = useMemo(
    () => buildSparklineGeometry(score?.history, weights, SPARKLINE_WIDTH, SPARKLINE_HEIGHT),
    [score?.history, weights],
  );

  const isCustomWeights =
    weights.fundamental !== DEFAULT_SCORE_WEIGHTS.fundamental ||
    weights.capital !== DEFAULT_SCORE_WEIGHTS.capital ||
    weights.news !== DEFAULT_SCORE_WEIGHTS.news ||
    weights.behavior !== DEFAULT_SCORE_WEIGHTS.behavior;

  const updateWeight = (dim: ScoreDimension, nextVal: number) => {
    setWeights((prev) => ({ ...prev, [dim]: nextVal }));
  };

  const resetWeights = () => setWeights({ ...DEFAULT_SCORE_WEIGHTS });

  const disclaimerText = score?.disclaimer || SCORE_DISCLAIMER;

  const factorTabs = useMemo(() => {
    const tabs = SCORE_DIMENSIONS.map((dim) => {
      const items = parsedFactors.byDimension[dim.key];
      return {
        key: dim.key,
        label: dim.label,
        children: (
          <Space orientation="vertical" size={6} style={{ width: "100%" }}>
            {dim.key === "fundamental" && parsedFactors.fundamentalScope && (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                统计口径：{parsedFactors.fundamentalScope}
              </Typography.Text>
            )}
            {dim.key === "behavior" && (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {BEHAVIOR_NEUTRAL_NOTE}
              </Typography.Text>
            )}
            {items.length === 0 ? (
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                暂无该维度明细因子数据
              </Typography.Text>
            ) : (
              <Row gutter={[12, 6]}>
                {items.map((item) => (
                  <Col key={item.key} xs={24} sm={12}>
                    <div
                      style={{
                        display: "flex",
                        justifyContent: "space-between",
                        alignItems: "center",
                        gap: 8,
                        fontSize: 12,
                      }}
                    >
                      <Typography.Text type="secondary">{item.label}</Typography.Text>
                      <Space size={6}>
                        <Typography.Text className="num">{item.rawText}</Typography.Text>
                        {item.percentile !== undefined && (
                          <Tag color="blue" style={{ marginInlineEnd: 0 }}>
                            分位 {item.percentile.toFixed(1)}%
                          </Tag>
                        )}
                      </Space>
                    </div>
                  </Col>
                ))}
              </Row>
            )}
            {dim.key === "news" && parsedFactors.citations.length > 0 && (
              <Space orientation="vertical" size={2} style={{ width: "100%", marginTop: 4 }}>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  近7日公开公告引用：
                </Typography.Text>
                {parsedFactors.citations.map((c, idx) => (
                  <Typography.Text key={`${c.date}-${idx}`} style={{ fontSize: 12 }}>
                    • {c.date ? `[${c.date}] ` : ""}
                    {c.title}
                  </Typography.Text>
                ))}
              </Space>
            )}
          </Space>
        ),
      };
    });
    return tabs;
  }, [parsedFactors]);

  return (
    <Card
      size="small"
      title={
        <Space size={8} wrap>
          <span>四维客观画像</span>
          {score?.trade_date && <Tag style={{ marginInlineEnd: 0 }}>数据日期 {score.trade_date}</Tag>}
          {isCustomWeights && (
            <Tag color="geekblue" style={{ marginInlineEnd: 0 }}>
              自定义权重
            </Tag>
          )}
        </Space>
      }
      extra={
        <Space size={8}>
          {isCustomWeights && (
            <Button size="small" onClick={resetWeights}>
              恢复等权
            </Button>
          )}
          {scoreQuery.isError && (
            <Button size="small" onClick={() => void scoreQuery.refetch()}>
              重试
            </Button>
          )}
        </Space>
      }
    >
      {scoreQuery.isPending ? (
        <div style={{ padding: "20px 0", textAlign: "center" }}>
          <Spin description="加载四维客观画像…" />
        </div>
      ) : !score ? (
        <Space orientation="vertical" size={8} style={{ width: "100%" }}>
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description={scoreQuery.isError ? "暂无该标的最新日频四维客观画像数据" : "暂无四维客观画像数据"}
          />
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {disclaimerText}
          </Typography.Text>
        </Space>
      ) : (
        <Space orientation="vertical" size="middle" style={{ width: "100%" }}>
          <Row gutter={[20, 16]}>
            <Col xs={24} lg={12}>
              <Space orientation="vertical" size={10} style={{ width: "100%" }}>
                <Space align="baseline" size={12} wrap>
                  <Typography.Text type="secondary">综合参考分</Typography.Text>
                  <Typography.Title level={3} className="num" style={{ margin: 0 }}>
                    {weightedTotal !== null ? weightedTotal.toFixed(2) : "—"}
                  </Typography.Title>
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    / 100（客观加权统计）
                  </Typography.Text>
                </Space>

                {SCORE_DIMENSIONS.map((dim) => {
                  const val = score[dim.scoreField];
                  const safeVal = Number.isFinite(val) ? val : 0;
                  return (
                    <div key={dim.key}>
                      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center", gap: 8 }}>
                        <Space size={6} wrap>
                          <Typography.Text strong style={{ fontSize: 13 }}>
                            {dim.label}
                          </Typography.Text>
                          {dim.note && (
                            <Typography.Text type="secondary" style={{ fontSize: 11 }}>
                              {dim.note}
                            </Typography.Text>
                          )}
                        </Space>
                        <Typography.Text className="num" strong>
                          {safeVal.toFixed(1)}
                        </Typography.Text>
                      </div>
                      <Progress
                        percent={Math.max(0, Math.min(100, safeVal))}
                        showInfo={false}
                        size="small"
                        strokeColor={dim.color}
                        aria-label={`${dim.label}分值`}
                      />
                    </div>
                  );
                })}
              </Space>
            </Col>

            <Col xs={24} lg={12}>
              <Space orientation="vertical" size={12} style={{ width: "100%" }}>
                <div>
                  <Typography.Text strong style={{ fontSize: 13 }}>
                    自定义权重调节（实时重算综合参考分）
                  </Typography.Text>
                  <Row gutter={[12, 4]} style={{ marginTop: 6 }}>
                    {SCORE_DIMENSIONS.map((dim) => (
                      <Col key={dim.key} xs={12}>
                        <div style={{ display: "flex", justifyContent: "space-between", fontSize: 12 }}>
                          <Typography.Text type="secondary">{dim.label}</Typography.Text>
                          <Typography.Text className="num">{weightPercents[dim.key]}%</Typography.Text>
                        </div>
                        <Slider
                          min={0}
                          max={100}
                          step={5}
                          value={weights[dim.key]}
                          onChange={(v) => updateWeight(dim.key, v)}
                          ariaLabelForHandle={`${dim.label}权重`}
                          styles={{ root: { margin: "4px 0 6px" } }}
                        />
                      </Col>
                    ))}
                  </Row>
                </div>

                <div>
                  <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
                    <Typography.Text strong style={{ fontSize: 13 }}>
                      近 {HISTORY_DAYS} 日综合参考分走势
                    </Typography.Text>
                    {sparkline && (
                      <Typography.Text type="secondary" className="num" style={{ fontSize: 12 }}>
                        区间 {sparkline.min.toFixed(1)} ~ {sparkline.max.toFixed(1)}
                      </Typography.Text>
                    )}
                  </div>
                  {sparkline ? (
                    <div style={{ marginTop: 6 }}>
                      <svg
                        role="img"
                        aria-label="近30日四维综合参考分走势图"
                        viewBox={`0 0 ${SPARKLINE_WIDTH} ${SPARKLINE_HEIGHT}`}
                        style={{
                          width: "100%",
                          height: SPARKLINE_HEIGHT,
                          display: "block",
                          background: "rgba(128,128,128,0.04)",
                          borderRadius: 6,
                        }}
                      >
                        <polyline
                          fill="none"
                          stroke="#1677ff"
                          strokeWidth={2}
                          strokeLinejoin="round"
                          strokeLinecap="round"
                          points={sparkline.polyline}
                        />
                        {sparkline.points.map((pt) => (
                          <circle key={pt.date} cx={pt.x} cy={pt.y} r={2.2} fill="#1677ff">
                            <title>{`${pt.date}: ${pt.value.toFixed(2)}`}</title>
                          </circle>
                        ))}
                      </svg>
                      <div
                        style={{
                          display: "flex",
                          justifyContent: "space-between",
                          fontSize: 11,
                          marginTop: 2,
                        }}
                      >
                        <Typography.Text type="secondary">{sparkline.startDate}</Typography.Text>
                        <Typography.Text type="secondary">{sparkline.endDate}</Typography.Text>
                      </div>
                    </div>
                  ) : (
                    <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                      暂无足够历史走势样本
                    </Typography.Text>
                  )}
                </div>
              </Space>
            </Col>
          </Row>

          <div>
            <Typography.Text strong style={{ fontSize: 13 }}>
              透明因子与截面分位明细
            </Typography.Text>
            {parsedFactors.flatItems.length > 0 &&
            SCORE_DIMENSIONS.every((d) => parsedFactors.byDimension[d.key].length === 0) ? (
              <Row gutter={[12, 6]} style={{ marginTop: 8 }}>
                {parsedFactors.flatItems.map((item) => (
                  <Col key={item.key} xs={12} sm={8} md={6}>
                    <Space size={6}>
                      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                        {item.label}
                      </Typography.Text>
                      <Typography.Text className="num" style={{ fontSize: 12 }}>
                        {item.rawText}
                      </Typography.Text>
                    </Space>
                  </Col>
                ))}
              </Row>
            ) : (
              <Tabs size="small" style={{ marginTop: 4 }} items={factorTabs} />
            )}
          </div>

          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            {disclaimerText}
          </Typography.Text>
        </Space>
      )}
    </Card>
  );
});
