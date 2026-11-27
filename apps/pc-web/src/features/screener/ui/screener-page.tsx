import {
  type AIQueryResp,
  type CondNode,
  conditionToRuleInput,
  describeCondition,
  fmtPrice,
  fmtVol,
  isGroupNode,
  joinSymbol,
  MARKETS,
  marketLabel,
  validateCondition,
} from "@hq/shared";
import { Alert, Button, Card, Input, Select, Space, Table, Tag, Tooltip, Typography } from "antd";
import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { useCreateRule } from "@/features/rules";
import { useNotify } from "@/shared/ui/notify";
import { PctText } from "@/shared/ui/pct-text";
import { useAIMeta, useNl2Condition, useScreen } from "../api/screener";
import { ConditionBuilder } from "./condition-builder";

type ResultRow = AIQueryResp["symbols"][number];

/** 选股工作台（B29）：组件式条件编排器为主入口，AI 一句话生成条件后可继续编辑；
 * 立即选股走 /ai/screen 条件直查；订阅以「产出当前结果的条件」为准（编辑中的条件不影响已出结果）。 */
export function ScreenerPage() {
  const nav = useNavigate();
  const notify = useNotify();
  const meta = useAIMeta();
  const screen = useScreen();
  const nl2cond = useNl2Condition();
  const createRule = useCreateRule();
  const [cond, setCond] = useState<CondNode | null>(null);
  const [market, setMarket] = useState("A_SHARE");
  const [nl, setNl] = useState("");

  const errs = cond && meta.data ? validateCondition(cond, meta.data) : [];
  const result = screen.data;
  const resultIsGroup = result ? isGroupNode(result.condition) : false;

  const runScreen = (node: CondNode | null) => {
    if (!node) return notify.warning("先添加至少一个条件");
    if (!meta.data) return;
    const problems = validateCondition(node, meta.data);
    if (problems.length > 0) return notify.warning(problems[0] ?? "条件不完整");
    screen.mutate(node, { onError: (e) => notify.error(e) });
  };

  const aiFill = () => {
    const q = nl.trim();
    if (!q) return notify.warning("输入自然语言描述，AI 生成条件后可继续用积木调整");
    nl2cond.mutate(q, {
      onSuccess: (r) => {
        setCond(r.condition);
        notify.success("条件已生成并填入编辑器，可继续调整");
        runScreen(r.condition);
      },
      onError: (e) => notify.error(e),
    });
  };

  const subscribe = (symbol: string) => {
    if (!result) return;
    const mapped = conditionToRuleInput(result.condition, market, symbol);
    if (!mapped.ok) return notify.warning(mapped.reason);
    createRule.mutate(mapped.rule, {
      onSuccess: () => notify.success(`${symbol} 预警规则已创建（经 outbox 广播到 Flink）`),
      onError: (e) => notify.error(e),
    });
  };

  return (
    <Space orientation="vertical" size="large" style={{ width: "100%" }}>
      <Card
        title="选股工作台"
        extra={
          <Tooltip title="/ai/screen 暂不区分市场；此处决定订阅预警与查看 K 线所用的市场">
            <Space size={6}>
              <Typography.Text type="secondary">订阅市场</Typography.Text>
              <Select
                value={market}
                onChange={setMarket}
                style={{ width: 100 }}
                options={MARKETS.map((m) => ({ value: m, label: marketLabel(m) }))}
                aria-label="订阅市场"
              />
            </Space>
          </Tooltip>
        }
      >
        {meta.isError && (
          <Alert
            type="warning"
            showIcon
            style={{ marginBottom: 12 }}
            title="白名单元数据加载失败"
            action={
              <Button size="small" onClick={() => void meta.refetch()}>
                重试
              </Button>
            }
          />
        )}
        <Space.Compact style={{ width: "100%", marginBottom: 10 }}>
          <Input
            placeholder="AI 辅助：用一句话描述，生成条件后可继续用下方积木调整"
            value={nl}
            onChange={(e) => setNl(e.target.value)}
            onPressEnter={aiFill}
            maxLength={500}
          />
          <Button loading={nl2cond.isPending} onClick={aiFill}>
            AI 生成条件
          </Button>
        </Space.Compact>

        {meta.data ? (
          <ConditionBuilder meta={meta.data} value={cond} onChange={setCond} onClear={() => setCond(null)} />
        ) : (
          !meta.isError && <Typography.Text type="secondary">条件块加载中…</Typography.Text>
        )}

        <Space style={{ marginTop: 12 }}>
          <Button type="primary" loading={screen.isPending} onClick={() => runScreen(cond)}>
            立即选股
          </Button>
          {errs.length > 0 && <Typography.Text type="danger">{errs[0]}</Typography.Text>}
        </Space>
      </Card>

      {result && (
        <Card
          title="选股结果"
          extra={
            <Space wrap>
              <Tag color="blue" style={{ maxWidth: 480, whiteSpace: "normal", height: "auto" }}>
                {describeCondition(result.condition)}
              </Tag>
              <Tag>v{result.condition_version}</Tag>
              {result.cached && <Tag color="green">缓存</Tag>}
            </Space>
          }
        >
          <Table<ResultRow>
            rowKey="symbol"
            size="small"
            pagination={{ pageSize: 10 }}
            loading={screen.isPending}
            dataSource={result.symbols}
            locale={{ emptyText: "没有匹配的标的" }}
            columns={[
              {
                title: "代码",
                dataIndex: "symbol",
                render: (v: string) => (
                  <Button
                    type="link"
                    style={{ paddingInline: 0 }}
                    onClick={() => nav(`/chart?symbol=${joinSymbol(market, v)}`)}
                  >
                    {v}
                  </Button>
                ),
              },
              { title: "最新价", dataIndex: "last", render: (v: number) => <span className="num">{fmtPrice(v)}</span> },
              { title: "涨跌幅", dataIndex: "pct", render: (v: number) => <PctText value={v} /> },
              { title: "成交量", dataIndex: "volume", render: (v: number) => fmtVol(v) },
              {
                title: "订阅预警",
                width: 130,
                render: (_, row) => (
                  <Tooltip
                    title={
                      resultIsGroup ? "组合条件暂不支持订阅：可按单一条件逐块创建" : "以产出本结果的条件为此票创建预警"
                    }
                  >
                    <Button
                      size="small"
                      type="primary"
                      ghost
                      disabled={resultIsGroup}
                      loading={createRule.isPending && createRule.variables?.symbol === row.symbol}
                      onClick={() => subscribe(row.symbol)}
                    >
                      订阅
                    </Button>
                  </Tooltip>
                ),
              },
            ]}
          />
        </Card>
      )}
    </Space>
  );
}
