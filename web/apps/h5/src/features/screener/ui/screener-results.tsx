import { type AIQueryResp, describeCondition, fmtPrice, fmtVol, SCORE_DISCLAIMER } from "@hq/shared";
import { PctText } from "@hq/web-core";
import { Button, Card, List, NoticeBar, Tag } from "antd-mobile";
import { useState } from "react";
import { hasAnyScore, ScoreBadges, ScreenerScoreDetail } from "@/shared/ui/score-summary";
import { describeResultBadges } from "../lib/result-badges";

interface ScreenerResultsProps {
  result: AIQueryResp;
  resultHasDaily: boolean;
  subscribingSymbol: string | null;
  onSubscribe: (symbol: string) => void;
  onOpenSaveRadar: () => void;
}

/** 选股结果展示：客观盘面汇总、条件摘要、策略雷达入口与标的卡片列表。 */
export function ScreenerResults({
  result,
  resultHasDaily,
  subscribingSymbol,
  onSubscribe,
  onOpenSaveRadar,
}: ScreenerResultsProps) {
  const [expandedSymbol, setExpandedSymbol] = useState<string | null>(null);
  const market = result.market ?? "A_SHARE";
  const anyRowHasScore = result.symbols.some((r) =>
    hasAnyScore({
      total: r.score_total,
      fundamental: r.score_fundamental,
      capital: r.score_capital,
      news: r.score_news,
      behavior: r.score_behavior,
    }),
  );

  return (
    <>
      {result.summary && (
        <Card title="盘面客观汇总" style={{ marginTop: 10 }}>
          <div style={{ display: "flex", gap: 16, flexWrap: "wrap", marginBottom: 8 }}>
            <div>
              <div style={{ fontSize: 18, fontWeight: 600 }}>{result.summary.total}</div>
              <div style={{ fontSize: 12, color: "#666" }}>命中标的</div>
            </div>
            <div>
              <div style={{ fontSize: 18, fontWeight: 600 }}>
                <PctText value={result.summary.avg_pct} />
              </div>
              <div style={{ fontSize: 12, color: "#666" }}>平均涨跌幅</div>
            </div>
            <div>
              <div style={{ fontSize: 18, fontWeight: 600 }}>
                {result.summary.up_count} / {result.summary.down_count}
              </div>
              <div style={{ fontSize: 12, color: "#666" }}>涨 / 跌</div>
            </div>
            {result.summary.total_amount > 0 && (
              <div>
                <div style={{ fontSize: 18, fontWeight: 600 }}>{fmtVol(result.summary.total_amount)}元</div>
                <div style={{ fontSize: 12, color: "#666" }}>累计成交额</div>
              </div>
            )}
          </div>
          {result.summary.highlights.map((h) => (
            <div key={h} style={{ fontSize: 13, marginBottom: 2 }}>
              • {h}
            </div>
          ))}
          <div style={{ fontSize: 12, color: "#999", marginTop: 6 }}>{result.summary.disclaimer}</div>
        </Card>
      )}

      <div className="cond-summary">
        条件：{describeCondition(result.condition)}
        {result.changes ? `｜${result.changes}` : ""}
      </div>
      <div style={{ display: "flex", gap: 8, flexWrap: "wrap", marginBottom: 8 }}>
        <Button size="small" color="primary" onClick={onOpenSaveRadar}>
          保存为策略雷达
        </Button>
        {resultHasDaily && (
          <Tag color="warning" fill="outline">
            含日频指标，仅支持策略雷达
          </Tag>
        )}
      </div>
      {resultHasDaily && (
        <div style={{ marginBottom: 8 }}>
          <NoticeBar
            content="该结果含日频技术指标，不支持单票实时预警；请点击「保存为策略雷达」全市场监听"
            color="alert"
            wrap
          />
        </div>
      )}
      <List>
        {result.symbols.map((r) => {
          const badges = describeResultBadges(r);
          const scores = {
            total: r.score_total,
            fundamental: r.score_fundamental,
            capital: r.score_capital,
            news: r.score_news,
            behavior: r.score_behavior,
          };
          const rowHasScore = hasAnyScore(scores);
          const isExpanded = expandedSymbol === r.symbol;
          return (
            <List.Item
              key={r.symbol}
              extra={
                resultHasDaily ? (
                  <Tag color="default" fill="outline">
                    仅雷达
                  </Tag>
                ) : (
                  <Button
                    size="mini"
                    color="primary"
                    fill="outline"
                    loading={subscribingSymbol === r.symbol}
                    onClick={() => onSubscribe(r.symbol)}
                  >
                    订阅
                  </Button>
                )
              }
              description={
                <>
                  <div>
                    价 {fmtPrice(r.last)}｜涨跌 <PctText value={r.pct} />
                    {typeof r.amount === "number" && r.amount > 0 ? `｜额 ${fmtVol(r.amount)}元` : ""}｜量{" "}
                    {fmtVol(r.volume)}
                    {r.hit_reason ? `｜${r.hit_reason}` : ""}
                  </div>
                  {rowHasScore && (
                    <div
                      style={{
                        display: "flex",
                        alignItems: "center",
                        justifyContent: "space-between",
                        gap: 6,
                        flexWrap: "wrap",
                        marginTop: 4,
                      }}
                    >
                      <ScoreBadges scores={scores} />
                      <button
                        type="button"
                        className="link-button"
                        style={{ fontSize: 11, padding: 0 }}
                        onClick={() => setExpandedSymbol(isExpanded ? null : r.symbol)}
                      >
                        {isExpanded ? "收起明细" : "因子明细"}
                      </button>
                    </div>
                  )}
                  {rowHasScore && isExpanded && <ScreenerScoreDetail market={market} symbol={r.symbol} />}
                  {badges.length > 0 && (
                    <div style={{ display: "flex", gap: 4, flexWrap: "wrap", marginTop: 4 }}>
                      {badges.map((b) => (
                        <Tag key={b.key} fill="outline" style={{ fontSize: 11 }}>
                          {b.label}
                        </Tag>
                      ))}
                    </div>
                  )}
                </>
              }
            >
              {r.symbol}
              {r.name ? ` ${r.name}` : ""}
            </List.Item>
          );
        })}
      </List>
      {anyRowHasScore && (
        <div data-testid="screener-score-disclaimer" style={{ fontSize: 11, color: "#94a3b8", marginTop: 6 }}>
          {SCORE_DISCLAIMER}
        </div>
      )}
      {result.symbols.length === 0 && <div className="empty-hint">没有匹配的标的</div>}
    </>
  );
}
