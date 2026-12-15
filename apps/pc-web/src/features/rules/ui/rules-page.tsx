import { type AlertRule, DEMO_SYMBOLS, describeCondition, MARKETS, marketLabel } from "@hq/shared";
import { aiMetaQuery } from "@hq/web-core";
import { useQuery } from "@tanstack/react-query";
import { Button, Card, Empty, Form, InputNumber, Popconfirm, Select, Switch, Table } from "antd";
import { useMemo } from "react";
import { api } from "@/shared/api";
import { useNotify } from "@/shared/ui/notify";
import { useCreateRule, useDeleteRule, useRules, useUpdateRuleStatus } from "../api/rules";

const FALLBACK_RULE_TYPES = [
  { value: "PRICE_ABOVE", label: "价格高于" },
  { value: "PRICE_BELOW", label: "价格低于" },
  { value: "PRICE_RANGE", label: "价格区间" },
  { value: "PCT_CHANGE", label: "涨跌幅超过" },
  { value: "INDICATOR", label: "成交量突破" },
];

interface CreateForm {
  market: string;
  symbol: string;
  ruleType: string;
  threshold?: number;
  low?: number;
  high?: number;
  cooldownSec?: number;
}

function toCondition(v: CreateForm): Record<string, unknown> {
  if (v.ruleType === "PRICE_RANGE") return { low: v.low, high: v.high };
  // T0 实时子集：仅 INDICATOR/VOLUME（ADR-042 §8 映射口径）
  if (v.ruleType === "INDICATOR") return { indicator: "VOLUME", op: ">", value: v.threshold };
  return { threshold: v.threshold };
}

/** 规则类型选项由 /ai/meta 驱动（rule_type 去重），元数据不可达时回退本地清单。 */
function useRuleTypes() {
  const meta = useQuery(aiMetaQuery(api));
  return useMemo(() => {
    if (!meta.data) return FALLBACK_RULE_TYPES;
    const seen = new Map<string, string>();
    for (const t of meta.data.query_types) {
      if (t.rule_type) seen.set(t.rule_type, t.label);
    }
    if (seen.has("INDICATOR")) seen.set("INDICATOR", "成交量突破");
    return Array.from(seen, ([value, label]) => ({ value, label }));
  }, [meta.data]);
}

export function RulesPage() {
  const [form] = Form.useForm<CreateForm>();
  const notify = useNotify();
  const ruleTypes = useRuleTypes();
  const rules = useRules();
  const create = useCreateRule();
  const updateStatus = useUpdateRuleStatus();
  const remove = useDeleteRule();

  const onCreate = (v: CreateForm) =>
    create.mutate(
      {
        market: v.market,
        symbol: v.symbol,
        ruleType: v.ruleType,
        condition: JSON.stringify(toCondition(v)),
        cooldownSec: v.cooldownSec ?? 60,
        status: 1,
      },
      {
        onSuccess: () => {
          notify.success("规则已创建（经 outbox 广播到 Flink）");
          form.resetFields();
        },
        onError: (e) => notify.error(e),
      },
    );

  return (
    <Card title="预警规则">
      <Form<CreateForm>
        form={form}
        layout="inline"
        onFinish={onCreate}
        style={{ marginBottom: 16, rowGap: 8 }}
        initialValues={{ market: "A_SHARE", ruleType: "PRICE_ABOVE", cooldownSec: 60 }}
      >
        <Form.Item name="market" rules={[{ required: true }]}>
          <Select style={{ width: 100 }} options={MARKETS.map((m) => ({ value: m, label: marketLabel(m) }))} />
        </Form.Item>
        <Form.Item name="symbol" rules={[{ required: true, message: "请选择代码" }]}>
          <Select
            style={{ width: 130 }}
            placeholder="代码"
            showSearch
            options={DEMO_SYMBOLS.map((s) => ({ value: s, label: s }))}
          />
        </Form.Item>
        <Form.Item name="ruleType" rules={[{ required: true }]}>
          <Select style={{ width: 150 }} options={ruleTypes} />
        </Form.Item>
        <Form.Item noStyle shouldUpdate={(a, b) => a.ruleType !== b.ruleType}>
          {({ getFieldValue }) =>
            getFieldValue("ruleType") === "PRICE_RANGE" ? (
              <>
                <Form.Item name="low" rules={[{ required: true, message: "下限" }]}>
                  <InputNumber placeholder="下限" min={0} />
                </Form.Item>
                <Form.Item
                  name="high"
                  dependencies={["low"]}
                  rules={[
                    { required: true, message: "上限" },
                    ({ getFieldValue: get }) => ({
                      validator: (_, v) =>
                        v == null || v > (get("low") ?? Number.NEGATIVE_INFINITY)
                          ? Promise.resolve()
                          : Promise.reject(new Error("上限需大于下限")),
                    }),
                  ]}
                >
                  <InputNumber placeholder="上限" min={0} />
                </Form.Item>
              </>
            ) : (
              <Form.Item name="threshold" rules={[{ required: true, message: "阈值" }]}>
                <InputNumber placeholder="阈值" min={0} />
              </Form.Item>
            )
          }
        </Form.Item>
        <Form.Item name="cooldownSec">
          <InputNumber placeholder="冷却(秒)" min={0} style={{ width: 110 }} />
        </Form.Item>
        <Button type="primary" htmlType="submit" loading={create.isPending}>
          新增
        </Button>
      </Form>

      <Table<AlertRule>
        rowKey="id"
        size="middle"
        loading={rules.isPending}
        pagination={false}
        locale={{
          emptyText: rules.isError ? (
            <Empty description="规则加载失败">
              <Button onClick={() => void rules.refetch()}>重试</Button>
            </Empty>
          ) : (
            <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description="还没有规则，用上方表单创建第一条预警" />
          ),
        }}
        dataSource={rules.data ?? []}
        columns={[
          { title: "市场", dataIndex: "market", render: (m: string) => marketLabel(m) },
          { title: "代码", dataIndex: "symbol" },
          {
            title: "类型",
            dataIndex: "ruleType",
            render: (t: string) => ruleTypes.find((x) => x.value === t)?.label ?? t,
          },
          {
            title: "条件",
            dataIndex: "condition",
            ellipsis: true,
            render: (c: string, r) => {
              try {
                // 规则侧 type 在 ruleType 字段，条件 JSON 无 type（docs/04 RuleMsg 契约）
                return describeCondition({ type: r.ruleType, ...JSON.parse(c) });
              } catch {
                return c;
              }
            },
          },
          { title: "冷却(秒)", dataIndex: "cooldownSec" },
          { title: "版本", dataIndex: "version" },
          {
            title: "启用",
            dataIndex: "status",
            render: (s: number, r) => (
              <Switch
                checked={s === 1}
                loading={updateStatus.isPending && updateStatus.variables?.id === r.id}
                onChange={(enabled) =>
                  r.id != null && updateStatus.mutate({ id: r.id, enabled }, { onError: (e) => notify.error(e) })
                }
                aria-label="启用规则"
              />
            ),
          },
          {
            title: "操作",
            render: (_, r) => (
              <Popconfirm
                title="删除该规则？"
                okButtonProps={{ danger: true }}
                onConfirm={() =>
                  r.id != null
                    ? remove.mutateAsync(r.id).then(
                        () => notify.success("规则已删除"),
                        (e) => notify.error(e),
                      )
                    : undefined
                }
              >
                <Button danger size="small">
                  删除
                </Button>
              </Popconfirm>
            ),
          },
        ]}
      />
    </Card>
  );
}
