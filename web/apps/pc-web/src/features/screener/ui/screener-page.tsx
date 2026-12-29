import { MARKETS, marketLabel, QUICK_PROMPTS } from "@hq/shared";
import { Alert, Button, Card, Input, Select, Space, Tag, Typography } from "antd";
import { useNavigate } from "react-router-dom";
import { useScreenerWorkbench } from "../model/use-screener-workbench";
import { ChatHistory } from "./chat-history";
import { ConditionBuilder } from "./condition-builder";
import { FilterPanel } from "./filter-panel";
import { ResultsTable } from "./results-table";
import { SaveRadarModal } from "./save-radar-modal";
import { SummaryCard } from "./summary-card";
import { TemplateGallery } from "./template-gallery";

/** AI 选股工作台：声明式视图，业务逻辑收口在 useScreenerWorkbench。 */
export function ScreenerPage() {
  const nav = useNavigate();
  const wb = useScreenerWorkbench();

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      <Card
        title="AI 对话选股工作台"
        extra={
          <Space size={10} wrap>
            <Space size={6}>
              <Typography.Text type="secondary">市场</Typography.Text>
              <Select
                value={wb.market}
                onChange={wb.changeMarket}
                style={{ width: 100 }}
                options={MARKETS.map((m) => ({ value: m, label: marketLabel(m) }))}
                aria-label="筛选市场"
              />
            </Space>
            <Space size={6}>
              <Typography.Text type="secondary">排序</Typography.Text>
              <Select
                value={wb.sortBy}
                onChange={wb.changeSortBy}
                style={{ width: 175 }}
                options={wb.sortOptions}
                aria-label="结果排序"
              />
            </Space>
            {(wb.bubbles.length > 0 || wb.snapshots.length > 0) && (
              <Button size="small" disabled={wb.snapshots.length === 0 || wb.chat.isPending} onClick={wb.undoChat}>
                撤回上一轮
              </Button>
            )}
            {(wb.bubbles.length > 0 || wb.cond) && (
              <Button size="small" onClick={wb.resetChat}>
                新对话
              </Button>
            )}
          </Space>
        }
      >
        {wb.meta.isError && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 12 }}
            title="白名单元数据加载失败"
            action={
              <Button size="small" onClick={() => void wb.meta.refetch()}>
                重试
              </Button>
            }
          />
        )}

        <Space.Compact style={{ width: "100%", marginBottom: 8 }}>
          <Input
            placeholder={
              wb.cond
                ? "多轮追问：如「去掉ST」「仅看主板」「叠加MACD金叉」「按成交额排」"
                : "AI 选股 / 问答：如「涨幅超过3%且均线多头」或「什么是量比」"
            }
            value={wb.nl}
            onChange={(e) => wb.setNl(e.target.value)}
            onPressEnter={() => wb.sendChat()}
            maxLength={500}
          />
          <Button type="primary" loading={wb.chat.isPending} disabled={wb.chat.isPending} onClick={() => wb.sendChat()}>
            {wb.cond ? "追问调整" : "AI 选股"}
          </Button>
        </Space.Compact>

        <Space size={6} wrap style={{ marginBottom: 10 }}>
          <Typography.Text type="secondary" style={{ fontSize: 12 }}>
            快捷试问：
          </Typography.Text>
          {QUICK_PROMPTS.map((p) => (
            <Tag
              key={p}
              aria-disabled={wb.chat.isPending}
              style={{
                cursor: wb.chat.isPending ? "not-allowed" : "pointer",
                opacity: wb.chat.isPending ? 0.5 : 1,
                marginInlineEnd: 0,
              }}
              onClick={wb.chat.isPending ? undefined : () => wb.sendChat(p)}
            >
              {p}
            </Tag>
          ))}
        </Space>

        <ChatHistory bubbles={wb.bubbles} />

        {wb.activeFilterEntries.length > 0 && (
          <div style={{ marginBottom: 10 }}>
            <Space size={6} wrap>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                已叠加过滤：
              </Typography.Text>
              {wb.activeFilterEntries.map((item) => (
                <Tag
                  key={item.key}
                  color="purple"
                  closable
                  onClose={() => wb.removeFilterKey(item.key)}
                  style={{ marginInlineEnd: 0 }}
                >
                  {item.label}
                </Tag>
              ))}
            </Space>
          </div>
        )}

        {wb.explain && (
          <Alert
            type={wb.explain.mode === "explain" ? "info" : "warning"}
            showIcon
            closable
            onClose={() => wb.setExplain(null)}
            style={{ marginBottom: 12 }}
            title={
              wb.explain.mode === "explain"
                ? "AI 概念解释"
                : wb.explain.mode === "off_topic"
                  ? "未识别为行情筛选问题"
                  : "暂不支持的条件维度"
            }
            description={wb.explain.text}
          />
        )}

        {wb.meta.data ? (
          <ConditionBuilder
            meta={wb.meta.data}
            value={wb.cond}
            onChange={wb.setCond}
            onClear={() => wb.setCond(null)}
          />
        ) : (
          !wb.meta.isError && <Typography.Text type="secondary">条件块加载中…</Typography.Text>
        )}

        <TemplateGallery
          current={wb.cond ? { condition: wb.cond, filters: wb.filters, sortBy: wb.sortBy } : null}
          onApply={wb.applyTemplate}
        />

        <FilterPanel value={wb.filters} onChange={wb.setFilters} />

        <Space style={{ marginTop: 12 }} wrap>
          <Button type="primary" loading={wb.screen.isPending} onClick={() => wb.runScreen(wb.cond)}>
            立即选股
          </Button>
          {wb.result && (
            <Button type="default" onClick={wb.openSaveRadar}>
              保存为策略雷达（全市场 Hook）
            </Button>
          )}
          {wb.errs.length > 0 && <Typography.Text type="danger">{wb.errs[0]}</Typography.Text>}
        </Space>
      </Card>

      {wb.result?.summary && <SummaryCard summary={wb.result.summary} />}

      {wb.result && (
        <ResultsTable
          result={wb.result}
          symbols={wb.rankedSymbols}
          market={wb.market}
          limit={wb.limit}
          loading={wb.screen.isPending || wb.chat.isPending}
          resultHasDaily={wb.resultHasDaily}
          scoreWeights={wb.scoreWeights}
          customScoreWeights={wb.customScoreWeights}
          visibleExtraKeys={wb.visibleExtraKeys}
          selectedRowKeys={wb.selectedRowKeys}
          subscribingSymbol={wb.createRule.isPending ? wb.createRule.variables?.symbol : undefined}
          onLimitChange={wb.changeLimit}
          onScoreWeightsChange={wb.setScoreWeights}
          onResetScoreWeights={wb.resetScoreWeights}
          onVisibleExtraKeysChange={wb.setVisibleExtraKeys}
          onSelectedRowKeysChange={wb.setSelectedRowKeys}
          onOpenChart={(symbolKey) => nav(`/chart?symbol=${encodeURIComponent(symbolKey)}`)}
          onExportCsv={wb.exportCsv}
          onAddSelectedToWatchlist={wb.addSelectedToWatchlist}
          onSubscribe={wb.subscribe}
          onOpenSaveRadar={wb.openSaveRadar}
          onManageHooks={() => nav("/hooks")}
        />
      )}

      <SaveRadarModal
        open={wb.radarOpen}
        market={wb.market}
        form={wb.radarForm}
        confirmLoading={wb.createRadar.isPending}
        enabledEndpoints={wb.enabledEndpoints}
        frequencyLoading={wb.frequency.isLoading}
        frequencyError={wb.frequency.isError}
        frequencyData={wb.frequency.data}
        freqAssessment={wb.freqAssessment}
        onCancel={wb.closeSaveRadar}
        onFinish={wb.onSaveRadar}
      />
    </Space>
  );
}
